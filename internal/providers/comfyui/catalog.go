// Package comfyui runs ComfyUI workflows on a ComfyUI server you run
// yourself. Workflows live in a folder (the catalog): each is an API-format
// export from ComfyUI's editor, with an optional manifest that names the
// inputs a caller may set. Before a workflow is queued, mediagen checks it
// against the server's /object_info so a missing custom node or model file is
// reported by name instead of failing halfway through a render.
package comfyui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// Graph is an API-format workflow: node id -> {class_type, inputs, _meta}.
type Graph map[string]*Node

// Node is one node of an API-format graph.
type Node struct {
	ClassType string         `json:"class_type"`
	Inputs    map[string]any `json:"inputs"`
	Meta      map[string]any `json:"_meta,omitempty"`
}

// Title is the node's title from the editor, if the export kept it.
func (n *Node) Title() string {
	if n.Meta != nil {
		if t, ok := n.Meta["title"].(string); ok {
			return t
		}
	}
	return ""
}

// Clone deep-copies the graph so a run can patch it.
func (g Graph) Clone() Graph {
	b, _ := json.Marshal(g)
	var out Graph
	_ = json.Unmarshal(b, &out)
	return out
}

// IDs returns the node ids in a stable order (numeric ids numerically).
func (g Graph) IDs() []string {
	ids := make([]string, 0, len(g))
	for id := range g {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return idLess(ids[i], ids[j]) })
	return ids
}

func idLess(a, b string) bool {
	var x, y int
	_, ea := fmt.Sscanf(a, "%d", &x)
	_, eb := fmt.Sscanf(b, "%d", &y)
	if ea == nil && eb == nil && fmt.Sprint(x) == a && fmt.Sprint(y) == b {
		return x < y
	}
	return a < b
}

// Input is one named input in a manifest.
type Input struct {
	Node        string   `json:"node"`
	Input       string   `json:"input"`
	Type        string   `json:"type,omitempty"` // string, integer, number, boolean, image, audio, video, file
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Minimum     *float64 `json:"minimum,omitempty"`
	Maximum     *float64 `json:"maximum,omitempty"`
}

// IsFile reports whether the input takes a local file that is uploaded first.
func (in Input) IsFile() bool {
	switch in.Type {
	case "image", "audio", "video", "file":
		return true
	}
	return false
}

// Manifest is the optional <name>.meta.json next to a workflow.
type Manifest struct {
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description,omitempty"`
	Kind        string           `json:"kind,omitempty"` // image, music, sfx, speech, video, other
	Inputs      map[string]Input `json:"inputs,omitempty"`
	Outputs     []string         `json:"outputs,omitempty"` // node ids to collect; default every saved file
	Tags        []string         `json:"tags,omitempty"`

	order []string // input names in file order
}

// InputNames returns the manifest's inputs in the order the file lists them.
func (m *Manifest) InputNames() []string {
	if len(m.order) == len(m.Inputs) {
		return m.order
	}
	var names []string
	for k := range m.Inputs {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

// Workflow is one entry of the catalog.
type Workflow struct {
	Name         string    `json:"name"`
	Path         string    `json:"path"`
	ManifestPath string    `json:"manifest,omitempty"`
	Manifest     *Manifest `json:"-"`
	Graph        Graph     `json:"-"`
	// Problem is set when the files could not be read; the entry is still
	// listed so the caller sees why.
	Problem string `json:"problem,omitempty"`
}

// NamePattern is what a workflow name may contain.
var NamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,80}$`)

// Dir returns the catalog folder: MEDIAGEN_COMFYUI_WORKFLOWS, else
// "comfyui-workflows" next to the config file.
func Dir() string {
	if d := config.Raw("MEDIAGEN_COMFYUI_WORKFLOWS"); d != "" {
		return config.ExpandHome(d)
	}
	return filepath.Join(filepath.Dir(config.Path()), "comfyui-workflows")
}

// DefaultDirText is the default shown in docs.
const DefaultDirText = "~/.config/mediagen/comfyui-workflows (next to the config file)"

// Load reads every workflow in dir. A missing folder is an empty catalog.
func Load(dir string) ([]*Workflow, error) {
	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not read the ComfyUI workflow folder").With("path", dir).
			Hint("the folder comes from MEDIAGEN_COMFYUI_WORKFLOWS, or workflows under [comfyui] in %s", config.Path())
	}
	var out []*Workflow
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".json") || strings.HasSuffix(n, ".meta.json") || strings.HasPrefix(n, ".") {
			continue
		}
		out = append(out, loadOne(dir, strings.TrimSuffix(n, ".json")))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Find loads one workflow by name.
func Find(dir, name string) (*Workflow, error) {
	if !NamePattern.MatchString(name) {
		return nil, errs.New(errs.Validation, "workflow names are letters, digits, . _ and - (no slashes)").With("workflow", name)
	}
	if _, err := os.Stat(filepath.Join(dir, name+".json")); err != nil {
		all, _ := Load(dir)
		var names []string
		for _, w := range all {
			names = append(names, w.Name)
		}
		e := errs.New(errs.Validation, "no ComfyUI workflow named %q", name).With("folder", dir)
		if len(names) > 0 {
			e.With("workflows", strings.Join(names, ", "))
		} else {
			e.Hint("the folder has no workflows yet: in ComfyUI use Workflow > Export (API) and save the file there as NAME.json")
		}
		return nil, e.Hint("comfyui_workflows lists every workflow and whether this ComfyUI can run it")
	}
	w := loadOne(dir, name)
	if w.Problem != "" {
		return nil, errs.New(errs.Validation, "workflow %q can't be used: %s", name, w.Problem).With("path", w.Path).
			Hint("re-export it from ComfyUI with Workflow > Export (API)")
	}
	return w, nil
}

func loadOne(dir, name string) *Workflow {
	w := &Workflow{Name: name, Path: filepath.Join(dir, name+".json")}
	b, err := os.ReadFile(w.Path)
	if err != nil {
		w.Problem = err.Error()
		return w
	}
	g, err := ParseGraph(b)
	if err != nil {
		w.Problem = errs.As(err).Message
		return w
	}
	w.Graph = g
	mp := filepath.Join(dir, name+".meta.json")
	if mb, err := os.ReadFile(mp); err == nil {
		w.ManifestPath = mp
		m, err := parseManifest(mb)
		if err != nil {
			w.Problem = "manifest: " + err.Error()
			return w
		}
		if err := m.validate(g); err != nil {
			w.Problem = "manifest: " + err.Error()
			return w
		}
		w.Manifest = m
	}
	if w.Manifest == nil {
		w.Manifest = &Manifest{}
	}
	return w
}

// ParseGraph reads an API-format workflow and explains the common mistake
// of saving the editor's format instead.
func ParseGraph(b []byte) (Graph, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(b, &probe); err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the workflow is not a JSON object")
	}
	if _, ok := probe["nodes"]; ok {
		if _, ok := probe["links"]; ok {
			return nil, errs.New(errs.Validation, "this is the editor's workflow format, not the API format").
				Hint("in ComfyUI use Workflow > Export (API) (older versions: enable dev mode options, then Save (API Format))")
		}
	}
	if p, ok := probe["prompt"]; ok && len(probe) <= 3 {
		// {"prompt": {...}, "client_id": ...}: the body of a /prompt request
		b = p
	}
	var g Graph
	if err := json.Unmarshal(b, &g); err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the workflow is not an API-format graph (node id -> {class_type, inputs})")
	}
	if len(g) == 0 {
		return nil, errs.New(errs.Validation, "the workflow has no nodes")
	}
	for id, n := range g {
		if n == nil || n.ClassType == "" {
			return nil, errs.New(errs.Validation, "node %s has no class_type, so this is not an API-format graph", id).
				Hint("in ComfyUI use Workflow > Export (API)")
		}
		if n.Inputs == nil {
			n.Inputs = map[string]any{}
		}
	}
	return g, nil
}

func parseManifest(b []byte) (*Manifest, error) {
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	var top map[string]json.RawMessage
	_ = json.Unmarshal(b, &top)
	m.order = objectKeys(top["inputs"])
	return &m, nil
}

var inputName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func (m *Manifest) validate(g Graph) error {
	switch m.Kind {
	case "", "image", "music", "sfx", "speech", "video", "other":
	default:
		return fmt.Errorf("kind %q is not one of image, music, sfx, speech, video, other", m.Kind)
	}
	for name, in := range m.Inputs {
		if !inputName.MatchString(name) {
			return fmt.Errorf("input name %q: use lower-case letters, digits and _", name)
		}
		n, ok := g[in.Node]
		if !ok {
			return fmt.Errorf("input %q points at node %q, which the workflow does not have", name, in.Node)
		}
		if in.Input == "" {
			return fmt.Errorf("input %q has no \"input\" (the field on node %s it sets)", name, in.Node)
		}
		if _, ok := n.Inputs[in.Input]; !ok {
			return fmt.Errorf("input %q: node %s (%s) has no input %q", name, in.Node, n.ClassType, in.Input)
		}
		switch in.Type {
		case "", "string", "integer", "number", "boolean", "image", "audio", "video", "file":
		default:
			return fmt.Errorf("input %q: type %q is not one of string, integer, number, boolean, image, audio, video, file", name, in.Type)
		}
	}
	for _, id := range m.Outputs {
		if _, ok := g[id]; !ok {
			return fmt.Errorf("outputs lists node %q, which the workflow does not have", id)
		}
	}
	return nil
}

// objectKeys returns a JSON object's keys in document order.
func objectKeys(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return keys
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			return keys
		}
	}
	return keys
}

// IsLink reports whether an input value is a link to another node's output
// (["4", 0]) rather than a literal.
func IsLink(v any) bool {
	a, ok := v.([]any)
	if !ok || len(a) != 2 {
		return false
	}
	_, s := a[0].(string)
	_, f := a[1].(float64)
	return s && f
}
