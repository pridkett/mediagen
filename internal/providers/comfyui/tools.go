package comfyui

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"mime"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

var workflowsSchema = []byte(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "name": {"type": "string", "pattern": "^[A-Za-z0-9._-]{1,80}$",
      "description": "Show one workflow in detail: its inputs, every literal node input that \"set\" can change, the node classes and model files it uses, and what this ComfyUI is missing. Default: list every workflow in the folder."},
    "check": {"type": "boolean", "default": true,
      "description": "Compare each workflow with what the ComfyUI server has loaded (GET /object_info) and report missing custom nodes and model files. false lists the folder without contacting ComfyUI."}
  }
}`)

var runSchema = []byte(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "workflow": {"type": "string", "pattern": "^[A-Za-z0-9._-]{1,80}$",
      "description": "Name of a workflow in the folder (comfyui_workflows lists them). Give exactly one of workflow, graph or prompt_id."},
    "graph": {"type": "object",
      "description": "A whole API-format workflow (ComfyUI: Workflow > Export (API)), for one-off runs of a graph that is not in the folder. It is checked against the server the same way."},
    "prompt_id": {"type": "string", "minLength": 1, "maxLength": 100,
      "description": "Collect the files of an earlier run that was still rendering when its wait ran out (its result gave this id). Waits up to wait_seconds again."},
    "inputs": {"type": "object",
      "description": "Values for the workflow's named inputs, from its manifest (comfyui_workflows shows them with types and defaults), e.g. {\"prompt\": \"a lantern-lit tavern\", \"width\": 1024}. Image, audio, video and file inputs take a local path, which is uploaded to ComfyUI first."},
    "set": {"type": "object",
      "description": "Change any literal node input directly, keyed \"NODE_ID.INPUT\", e.g. {\"3.steps\": 30, \"4.ckpt_name\": \"sdxl.safetensors\"}. Works with or without a manifest; comfyui_workflows with name shows every key. A value {\"file\": \"PATH\"} uploads a local file and uses its ComfyUI name."},
    "randomize_seeds": {"type": "boolean", "default": true,
      "description": "Give every seed / noise_seed input that the call did not set a new random value, so repeated calls make new pictures instead of returning ComfyUI's cached result. The seeds used are in the result and the sidecar."},
    "check": {"type": "boolean", "default": true,
      "description": "Before queueing, check the workflow against the server and stop with a list of missing custom nodes and model files. false sends it anyway (ComfyUI's own validation still applies)."},
    "dry_run": {"type": "boolean", "default": false,
      "description": "Patch the inputs and run the check, then return the graph that would be queued, without queueing it or uploading files."},
    "wait_seconds": {"type": "integer", "minimum": 0, "maximum": 7200, "default": 900,
      "description": "How long to wait for the render. If it is not done by then the result carries prompt_id and status \"running\"; call again with prompt_id to collect it. 0 queues and returns at once."}
  }
}`)

func init() {
	tool.Register(&tool.Tool{
		Name:  "comfyui_workflows",
		Title: "List ComfyUI workflows",
		Description: "List the ComfyUI workflows mediagen knows (the files in its workflow folder) and say for each whether the " +
			"ComfyUI server can run it right now: \"ready\", or \"missing\" with the custom nodes and model files it lacks and how to " +
			"get them. Each workflow shows its named inputs. Pass name for one workflow in detail, including every node input that " +
			"comfyui_run's \"set\" can change. Call this before comfyui_run to pick a workflow that will work.",
		Aliases:  []string{"workflows", "comfy-workflows"},
		Endpoint: "GET /object_info (ComfyUI)",
		Schema:   workflowsSchema,
		ReadOnly: true,
		Output: "JSON {server, folder, reachable, workflows:[{name, title, description, kind, status (ready|missing|broken|unchecked), " +
			"missing:[{kind (node|model|choice), node, class_type, input, value, similar, hint}], needs:{nodes, models}, inputs:[...]}]}. " +
			"With name, the workflow also has settable:[{key, class_type, title, value}].",
		Examples: []tool.Example{
			{Title: "What can this ComfyUI run?", Args: `{}`},
			{Title: "One workflow in detail", Args: `{"name":"sdxl-txt2img"}`},
			{Title: "List the folder without contacting ComfyUI", Args: `{"check":false}`},
		},
		Run: listWorkflows,
	})
	tool.Register(&tool.Tool{
		Name:  "comfyui_run",
		Title: "Run a ComfyUI workflow",
		Description: "Run a workflow on your own ComfyUI server and save what it makes (images, audio, video) like every other " +
			"mediagen tool: a file, a JSON sidecar with the inputs, seeds and the exact graph, and a preview for images. Pick a " +
			"workflow from the folder by name (comfyui_workflows lists them and what each needs) and fill its named inputs, or pass a " +
			"whole API-format graph. Before queueing, mediagen checks the workflow against the server and stops with the missing " +
			"custom nodes and model files by name instead of failing halfway. Seeds are randomized unless you set them. Long renders: " +
			"if wait_seconds runs out, call again with the returned prompt_id.",
		Aliases:     []string{"comfy"},
		Endpoint:    "POST /prompt, GET /history/{id}, GET /view (ComfyUI)",
		Schema:      runSchema,
		WritesFiles: true,
		Output: "One file per output the workflow saved (its own format: png, webp, mp4, flac...) plus a .json sidecar; " +
			"meta has prompt_id, workflow, server and the seeds used. If the render is still going when wait_seconds runs out: " +
			"data {prompt_id, status: \"running\"} and no files.",
		Examples: []tool.Example{
			{Title: "Run a catalog workflow", Args: `{"workflow":"sdxl-txt2img","inputs":{"prompt":"a lantern-lit tavern sign, painted, warm light"}}`},
			{Title: "Change node inputs directly", Args: `{"workflow":"sdxl-txt2img","inputs":{"prompt":"misty harbour at dawn"},"set":{"3.steps":30,"3.cfg":6.5}}`},
			{Title: "Image-to-image with a local file", Args: `{"workflow":"sdxl-img2img","inputs":{"prompt":"same scene at night","image":"~/art/street.png"}}`},
			{Title: "Check what would be sent", Args: `{"workflow":"sdxl-txt2img","inputs":{"prompt":"test"},"dry_run":true}`},
			{Title: "Collect a long render later", Args: `{"prompt_id":"6f1c2c8e-...","wait_seconds":1800}`},
		},
		Check: func(args tool.Args) error {
			n := 0
			for _, k := range []string{"workflow", "graph", "prompt_id"} {
				if args.Has(k) {
					n++
				}
			}
			if n != 1 {
				return errs.New(errs.Validation, "give exactly one of workflow, graph or prompt_id").
					Hint("comfyui_workflows lists the workflows in the folder")
			}
			if args.Has("inputs") && !args.Has("workflow") {
				return errs.New(errs.Validation, "inputs only applies to a workflow from the folder (it names that workflow's manifest inputs)").
					Hint("for a raw graph use \"set\" with NODE_ID.INPUT keys")
			}
			return nil
		},
		Run: run,
	})
}

func newClient(env *tool.Env) (*Client, error) {
	var timeout time.Duration
	if env != nil && env.Config != nil {
		timeout = env.Config.Timeout
	}
	return NewClient(timeout)
}

// workflowView is one workflow in comfyui_workflows' answer.
type workflowView struct {
	Name        string      `json:"name"`
	Title       string      `json:"title,omitempty"`
	Description string      `json:"description,omitempty"`
	Kind        string      `json:"kind,omitempty"`
	Status      string      `json:"status"`
	Problem     string      `json:"problem,omitempty"`
	Missing     []Missing   `json:"missing,omitempty"`
	Needs       *Needs      `json:"needs,omitempty"`
	Inputs      []inputView `json:"inputs,omitempty"`
	Path        string      `json:"path"`
	Manifest    string      `json:"manifest,omitempty"`
	Settable    []settable  `json:"settable,omitempty"`
}

type inputView struct {
	Name string `json:"name"`
	Input
}

type settable struct {
	Key       string `json:"key"`
	ClassType string `json:"class_type"`
	Title     string `json:"title,omitempty"`
	Value     any    `json:"value"`
}

func listWorkflows(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	c, err := newClient(env)
	if err != nil {
		return nil, err
	}
	dir := Dir()
	var flows []*Workflow
	if name := args.String("name"); name != "" {
		w, err := Find(dir, name)
		if err != nil {
			return nil, err
		}
		flows = []*Workflow{w}
	} else if flows, err = Load(dir); err != nil {
		return nil, err
	}
	data := map[string]any{"server": c.Base, "folder": dir}
	res := &tool.Result{Data: data}
	if len(flows) == 0 {
		res.Notes = append(res.Notes, "no workflows in "+dir+" yet: in ComfyUI use Workflow > Export (API) and save the file there as NAME.json; "+
			"add NAME.meta.json to name its inputs (`mediagen help comfyui`)")
	}
	var info map[string]NodeInfo
	check, _ := args["check"].(bool)
	if !args.Has("check") {
		check = true
	}
	if check && len(flows) > 0 {
		info, err = c.ObjectInfo(ctx)
		if err != nil {
			data["reachable"] = false
			data["error"] = errs.As(err).JSON()
			res.Notes = append(res.Notes, "could not reach ComfyUI, so the workflows are listed unchecked: "+errs.As(err).Message)
		} else {
			data["reachable"] = true
		}
	}
	views := make([]workflowView, 0, len(flows))
	for _, w := range flows {
		v := workflowView{Name: w.Name, Path: w.Path, Manifest: w.ManifestPath, Problem: w.Problem}
		if w.Problem != "" {
			v.Status = "broken"
			views = append(views, v)
			continue
		}
		m := w.Manifest
		v.Title, v.Description, v.Kind = m.Title, m.Description, m.Kind
		needs := NeedsOf(w.Graph)
		v.Needs = &needs
		for _, n := range m.InputNames() {
			v.Inputs = append(v.Inputs, inputView{Name: n, Input: m.Inputs[n]})
		}
		v.Status = "unchecked"
		if info != nil {
			rep := Check(w.Graph, info, fileKeys(m))
			v.Missing = rep.Missing
			v.Status = "ready"
			if !rep.Ready {
				v.Status = "missing"
			}
		}
		if args.Has("name") {
			v.Settable = settableOf(w.Graph)
		}
		views = append(views, v)
	}
	data["workflows"] = views
	return res, nil
}

// fileKeys are the node inputs a manifest fills with uploaded files.
func fileKeys(m *Manifest) map[string]bool {
	out := map[string]bool{}
	for _, in := range m.Inputs {
		if in.IsFile() {
			out[in.Node+"."+in.Input] = true
		}
	}
	return out
}

func settableOf(g Graph) []settable {
	var out []settable
	for _, id := range g.IDs() {
		n := g[id]
		for _, in := range sortedInputs(n.Inputs) {
			v := n.Inputs[in]
			if IsLink(v) {
				continue
			}
			if s, ok := v.(string); ok {
				v = truncate(s, 160)
			}
			out = append(out, settable{Key: id + "." + in, ClassType: n.ClassType, Title: n.Title(), Value: v})
		}
	}
	return out
}

func run(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	c, err := newClient(env)
	if err != nil {
		return nil, err
	}
	wait := 900
	if v, ok := args["wait_seconds"].(float64); ok {
		wait = int(v)
	}
	if id := args.String("prompt_id"); id != "" {
		return collect(ctx, env, c, args, id, nil, time.Duration(wait)*time.Second, map[string]any{"prompt_id": id})
	}

	var w *Workflow
	var g Graph
	if name := args.String("workflow"); name != "" {
		if w, err = Find(Dir(), name); err != nil {
			return nil, err
		}
		g = w.Graph.Clone()
	} else {
		raw, _ := json.Marshal(args["graph"])
		if g, err = ParseGraph(raw); err != nil {
			e := errs.As(err)
			return nil, e.Hint("\"graph\" takes the API format: an object of node id -> {class_type, inputs}")
		}
		w = &Workflow{Name: "", Manifest: &Manifest{}}
	}
	dry, _ := args["dry_run"].(bool)

	touched := map[string]bool{}
	uploaded := map[string]bool{}
	upload := func(path string) (string, error) {
		if dry {
			return "(would upload " + path + ")", nil
		}
		return c.Upload(ctx, path)
	}
	given, _ := args["inputs"].(map[string]any)
	if err := applyInputs(g, w.Manifest, given, touched, uploaded, upload); err != nil {
		return nil, errs.As(err).With("workflow", w.Name).
			Hint("comfyui_workflows with {\"name\": %q} lists the inputs with their types", w.Name)
	}
	sets, _ := args["set"].(map[string]any)
	if err := applySets(g, sets, touched, uploaded, upload); err != nil {
		return nil, err
	}
	seeds := map[string]any{}
	if r, ok := args["randomize_seeds"].(bool); !ok || r {
		seeds = randomizeSeeds(g, touched)
	} else {
		seeds = currentSeeds(g)
	}

	request := map[string]any{}
	if w.Name != "" {
		request["workflow"] = w.Name
	}
	if len(given) > 0 {
		request["inputs"] = given
		if p, ok := given["prompt"].(string); ok {
			request["prompt"] = p
		}
	}
	if len(sets) > 0 {
		request["set"] = sets
	}
	if needs := NeedsOf(g); len(needs.Models) > 0 {
		request["model"] = needs.Models[0]
	}

	var report *Report
	if chk, ok := args["check"].(bool); !ok || chk {
		info, err := c.ObjectInfo(ctx)
		if err != nil {
			return nil, err
		}
		skip := fileKeys(w.Manifest)
		for k := range uploaded {
			skip[k] = true
		}
		rep := Check(g, info, skip)
		report = &rep
		if !rep.Ready && !dry {
			return nil, missingError(w.Name, rep)
		}
	}
	if dry {
		data := map[string]any{"graph": g, "seeds": seeds, "request": request, "server": c.Base}
		if report != nil {
			data["check"] = report
		}
		return &tool.Result{Data: data, Notes: []string{"dry run: nothing was queued"}}, nil
	}

	id, err := c.Queue(ctx, g, "mediagen-"+fmt.Sprint(rand.Int64()))
	if err != nil {
		return nil, errs.As(err).With("workflow", w.Name)
	}
	request["seeds"] = seeds
	return collect(ctx, env, c, args, id, w, time.Duration(wait)*time.Second, request, g)
}

// applyInputs patches manifest inputs (with their defaults) into g.
func applyInputs(g Graph, m *Manifest, given map[string]any, touched, uploaded map[string]bool, upload func(string) (string, error)) error {
	for k := range given {
		if _, ok := m.Inputs[k]; !ok {
			names := m.InputNames()
			e := errs.New(errs.Validation, "this workflow has no input named %q", k)
			if len(names) > 0 {
				e.With("inputs", strings.Join(names, ", "))
			} else {
				e.Hint("it has no manifest, so it has no named inputs; use \"set\" with NODE_ID.INPUT keys instead")
			}
			return e
		}
	}
	for _, name := range m.InputNames() {
		in := m.Inputs[name]
		v, ok := given[name]
		if !ok {
			if in.Required {
				return errs.New(errs.Validation, "input %q is required", name).With("description", in.Description)
			}
			if in.Default == nil {
				continue
			}
			v = in.Default
		}
		v, err := coerce(name, in, v)
		if err != nil {
			return err
		}
		key := in.Node + "." + in.Input
		if in.IsFile() {
			p, ok := v.(string)
			if !ok {
				return errs.New(errs.Validation, "input %q takes a local file path", name)
			}
			if v, err = upload(p); err != nil {
				return err
			}
			uploaded[key] = true
		}
		g[in.Node].Inputs[in.Input] = v
		touched[key] = true
	}
	return nil
}

// coerce checks a value against the manifest's type, enum and range.
func coerce(name string, in Input, v any) (any, error) {
	bad := func(want string) error {
		return errs.New(errs.Validation, "input %q must be %s", name, want).With("received", fmt.Sprintf("%v", v))
	}
	switch in.Type {
	case "integer":
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			return nil, bad("a whole number")
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return nil, bad("a number")
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return nil, bad("true or false")
		}
	case "", "string", "image", "audio", "video", "file":
		if _, ok := v.(string); !ok && in.Type != "" {
			return nil, bad("a string")
		}
	}
	if f, ok := v.(float64); ok {
		if in.Minimum != nil && f < *in.Minimum {
			return nil, bad(fmt.Sprintf("at least %v", *in.Minimum))
		}
		if in.Maximum != nil && f > *in.Maximum {
			return nil, bad(fmt.Sprintf("at most %v", *in.Maximum))
		}
	}
	if len(in.Enum) > 0 {
		for _, e := range in.Enum {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				return v, nil
			}
		}
		var opts []string
		for _, e := range in.Enum {
			opts = append(opts, fmt.Sprint(e))
		}
		return nil, bad("one of " + strings.Join(opts, ", "))
	}
	return v, nil
}

// applySets patches "NODE.INPUT" keys.
func applySets(g Graph, sets map[string]any, touched, uploaded map[string]bool, upload func(string) (string, error)) error {
	keys := make([]string, 0, len(sets))
	for k := range sets {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		v := sets[k]
		i := strings.LastIndex(k, ".")
		if i <= 0 || i == len(k)-1 {
			return errs.New(errs.Validation, "set keys are NODE_ID.INPUT, e.g. \"3.steps\"").With("key", k)
		}
		node, input := k[:i], k[i+1:]
		n, ok := g[node]
		if !ok {
			return errs.New(errs.Validation, "set %q: the workflow has no node %q", k, node).
				With("nodes", strings.Join(g.IDs(), ", ")).
				Hint("comfyui_workflows with name lists every settable key")
		}
		if cur, ok := n.Inputs[input]; ok && IsLink(cur) {
			return errs.New(errs.Validation, "set %q: that input is wired to another node, not a value you can set", k).
				With("class_type", n.ClassType)
		}
		if obj, ok := v.(map[string]any); ok {
			p, ok := obj["file"].(string)
			if !ok || len(obj) != 1 {
				return errs.New(errs.Validation, "set %q: an object value must be {\"file\": \"PATH\"}", k)
			}
			name, err := upload(p)
			if err != nil {
				return err
			}
			v = name
			uploaded[k] = true
		}
		n.Inputs[input] = v
		touched[k] = true
	}
	return nil
}

var seedInputs = []string{"seed", "noise_seed"}

// randomizeSeeds sets every untouched literal seed to a random value.
func randomizeSeeds(g Graph, touched map[string]bool) map[string]any {
	out := map[string]any{}
	for _, id := range g.IDs() {
		for _, in := range seedInputs {
			v, ok := g[id].Inputs[in]
			if !ok {
				continue
			}
			key := id + "." + in
			if _, num := v.(float64); num && !touched[key] {
				v = float64(rand.Int64N(1 << 50))
				g[id].Inputs[in] = v
			}
			if _, num := v.(float64); num {
				out[key] = int64(v.(float64))
			}
		}
	}
	return out
}

func currentSeeds(g Graph) map[string]any {
	out := map[string]any{}
	for _, id := range g.IDs() {
		for _, in := range seedInputs {
			if v, ok := g[id].Inputs[in].(float64); ok {
				out[id+"."+in] = int64(v)
			}
		}
	}
	return out
}

func missingError(name string, rep Report) error {
	what := "this workflow"
	if name != "" {
		what = fmt.Sprintf("workflow %q", name)
	}
	var nodes, models, other int
	for _, m := range rep.Missing {
		switch m.Kind {
		case "node":
			nodes++
		case "model":
			models++
		default:
			other++
		}
	}
	var parts []string
	if nodes > 0 {
		parts = append(parts, plural(nodes, "custom node"))
	}
	if models > 0 {
		parts = append(parts, plural(models, "model file"))
	}
	if other > 0 {
		parts = append(parts, plural(other, "other value"))
	}
	e := errs.New(errs.Config, "this ComfyUI can't run %s: it is missing %s", what, strings.Join(parts, ", "))
	for _, m := range rep.Missing {
		label := fmt.Sprintf("node %s (%s)", m.Node, m.ClassType)
		val := "not installed"
		if m.Input != "" {
			label += " " + m.Input
			val = m.Value + " not found"
			if len(m.Similar) > 0 {
				val += "; the server has: " + strings.Join(m.Similar, ", ")
			}
		}
		e.With(label, val)
		e.Hint("%s", m.Hint)
	}
	return e.Hint("a model the server has under another name can be swapped in with \"set\", e.g. {\"4.ckpt_name\": \"...\"}").
		Hint("\"check\": false sends it anyway")
}

func plural(n int, s string) string {
	if n == 1 {
		return "1 " + s
	}
	return fmt.Sprintf("%d %ss", n, s)
}

// collect waits for a prompt and saves its files.
func collect(ctx context.Context, env *tool.Env, c *Client, args tool.Args, id string, w *Workflow, wait time.Duration, request map[string]any, graph ...Graph) (*tool.Result, error) {
	meta := map[string]any{"prompt_id": id, "server": c.Base}
	if w != nil && w.Name != "" {
		meta["workflow"] = w.Name
	}
	if s, ok := request["seeds"]; ok {
		meta["seeds"] = s
	}
	deadline := time.Now().Add(wait)
	delay := 500 * time.Millisecond
	var h *HistoryEntry
	for {
		var err error
		if h, err = c.History(ctx, id); err != nil {
			return nil, errs.As(err).With("prompt_id", id)
		}
		if h != nil && (h.Status.Completed || h.Status.StatusStr == "error" || h.Status.StatusStr == "success") {
			break
		}
		if !time.Now().Before(deadline) {
			return &tool.Result{Meta: meta, Data: map[string]any{"prompt_id": id, "status": "running"},
				Notes: []string{fmt.Sprintf("still rendering after %s; call comfyui_run with {\"prompt_id\": %q} to collect it", wait.Round(time.Second), id)}}, nil
		}
		select {
		case <-ctx.Done():
			return nil, errs.Wrap(errs.Network, ctx.Err(), "stopped waiting for ComfyUI").With("prompt_id", id).
				Hint("the job keeps running in ComfyUI; collect it later with {\"prompt_id\": %q}", id)
		case <-time.After(delay):
		}
		if delay < 2*time.Second {
			delay += 250 * time.Millisecond
		}
	}
	if h.Status.StatusStr == "error" {
		return nil, executionError(id, h)
	}
	var keep map[string]bool
	if w != nil && len(w.Manifest.Outputs) > 0 {
		keep = map[string]bool{}
		for _, n := range w.Manifest.Outputs {
			keep[n] = true
		}
	}
	files := outputFiles(h, keep)
	if len(files) == 0 {
		return nil, errs.New(errs.Upstream, "the workflow finished but saved no files").With("prompt_id", id).
			Hint("add a Save Image / Save Audio / Save Video node (Preview nodes only keep temporary files)")
	}
	res := &tool.Result{Meta: meta}
	hint := request["prompt"]
	if hint == nil {
		hint = request["workflow"]
	}
	if hint == nil {
		hint = "comfyui"
	}
	for i, f := range files {
		data, ctype, err := c.View(ctx, f)
		if err != nil {
			return nil, errs.As(err).With("prompt_id", id)
		}
		ext := strings.ToLower(filepath.Ext(f.Filename))
		mt := strings.TrimSpace(strings.SplitN(ctype, ";", 2)[0])
		if mt == "" || mt == "application/octet-stream" || strings.HasPrefix(mt, "text/") {
			if byExt := strings.SplitN(mime.TypeByExtension(ext), ";", 2)[0]; byExt != "" {
				mt = byExt
			}
		}
		if mt == "" {
			mt = "application/octet-stream"
		}
		if ext == "" {
			ext = tool.ExtForMIME(mt)
		}
		idx := 0
		if len(files) > 1 {
			idx = i + 1
		}
		side := map[string]any{
			"tool":     "comfyui_run",
			"source":   "comfyui",
			"request":  request,
			"response": meta,
			"comfyui":  f,
		}
		if len(graph) > 0 {
			side["graph"] = graph[0]
		}
		if w != nil && (w.Manifest.Kind != "" || len(w.Manifest.Tags) > 0) {
			block := map[string]any{"status": "candidate"}
			if kind := w.Manifest.Kind; kind != "" {
				if kind == "video" {
					kind = "other" // the library has no video kind yet
				}
				block["kind"] = kind
			}
			if len(w.Manifest.Tags) > 0 {
				block["tags"] = w.Manifest.Tags
			}
			side["library"] = block
		}
		saved, err := env.Save(args, fmt.Sprint(hint), ext, idx, data, mt, side)
		if err != nil {
			return nil, err
		}
		res.Files = append(res.Files, saved)
	}
	return res, nil
}

// outputFiles lists the saved files in a history entry, node by node. Temp
// files (Preview nodes) are used only when nothing was saved properly.
func outputFiles(h *HistoryEntry, keep map[string]bool) []OutputFile {
	var saved, temp []OutputFile
	ids := make([]string, 0, len(h.Outputs))
	for id := range h.Outputs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return idLess(ids[i], ids[j]) })
	for _, id := range ids {
		if keep != nil && !keep[id] {
			continue
		}
		out := h.Outputs[id]
		for _, key := range sortedRaw(out) {
			var list []OutputFile
			if json.Unmarshal(out[key], &list) != nil {
				continue
			}
			for _, f := range list {
				if f.Filename == "" {
					continue
				}
				f.Node, f.Key = id, key
				if f.Type == "temp" {
					temp = append(temp, f)
				} else {
					saved = append(saved, f)
				}
			}
		}
	}
	if len(saved) == 0 {
		return temp
	}
	return saved
}

func sortedRaw(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func executionError(id string, h *HistoryEntry) error {
	e := errs.New(errs.Upstream, "the workflow failed inside ComfyUI").With("prompt_id", id)
	for _, raw := range h.Status.Messages {
		var msg []json.RawMessage
		if json.Unmarshal(raw, &msg) != nil || len(msg) != 2 {
			continue
		}
		var kind string
		_ = json.Unmarshal(msg[0], &kind)
		if kind != "execution_error" {
			continue
		}
		var ee struct {
			NodeID           string `json:"node_id"`
			NodeType         string `json:"node_type"`
			ExceptionType    string `json:"exception_type"`
			ExceptionMessage string `json:"exception_message"`
		}
		if json.Unmarshal(msg[1], &ee) == nil {
			e.Message = fmt.Sprintf("the workflow failed inside ComfyUI at node %s (%s): %s", ee.NodeID, ee.NodeType, strings.TrimSpace(ee.ExceptionMessage))
			e.With("exception", ee.ExceptionType)
		}
	}
	if strings.Contains(strings.ToLower(e.Message), "out of memory") {
		e.Hint("the GPU ran out of memory: try a smaller width/height or batch size, or start ComfyUI with --lowvram")
	}
	return e.Hint("ComfyUI's console shows the full traceback")
}
