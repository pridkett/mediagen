package comfyui

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// fake is a ComfyUI stand-in: enough of /object_info, /prompt, /history,
// /view and /upload/image for the provider.
type fake struct {
	mu        sync.Mutex
	info      string
	queued    []map[string]any
	polls     int
	readyAt   int // history answers after this many polls
	failWith  string
	uploads   []string
	rejectAll bool
}

const objectInfo = `{
  "KSampler": {"input": {"required": {"seed": ["INT", {}], "steps": ["INT", {}], "cfg": ["FLOAT", {}],
     "sampler_name": [["euler", "dpmpp_2m"], {}], "scheduler": [["normal", "karras"], {}], "denoise": ["FLOAT", {}],
     "model": ["MODEL"], "positive": ["CONDITIONING"], "negative": ["CONDITIONING"], "latent_image": ["LATENT"]}}},
  "CheckpointLoaderSimple": {"input": {"required": {"ckpt_name": [["sd_xl_base_1.0.safetensors", "flux1-dev.safetensors"], {}]}}},
  "EmptyLatentImage": {"input": {"required": {"width": ["INT", {}], "height": ["INT", {}], "batch_size": ["INT", {}]}}},
  "CLIPTextEncode": {"input": {"required": {"text": ["STRING", {"multiline": true}], "clip": ["CLIP"]}}},
  "VAEDecode": {"input": {"required": {"samples": ["LATENT"], "vae": ["VAE"]}}},
  "SaveImage": {"input": {"required": {"images": ["IMAGE"], "filename_prefix": ["STRING", {}]}}, "output_node": true},
  "LoadImage": {"input": {"required": {"image": ["COMBO", {"options": ["example.png"], "image_upload": true}]}}}
}`

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/object_info":
		w.Write([]byte(f.info))
	case r.URL.Path == "/prompt":
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		if f.rejectAll {
			w.WriteHeader(400)
			w.Write([]byte(`{"error":{"type":"prompt_outputs_failed_validation","message":"Prompt outputs failed validation","details":""},
			  "node_errors":{"4":{"class_type":"CheckpointLoaderSimple","errors":[{"message":"Value not in list","details":"ckpt_name: 'x' not in [...]"}]}}}`))
			return
		}
		f.queued = append(f.queued, body["prompt"].(map[string]any))
		w.Write([]byte(`{"prompt_id":"p1","number":1,"node_errors":{}}`))
	case r.URL.Path == "/history/p1":
		f.polls++
		if f.polls <= f.readyAt {
			w.Write([]byte(`{}`))
			return
		}
		if f.failWith != "" {
			w.Write([]byte(`{"p1":{"status":{"status_str":"error","completed":false,"messages":[["execution_start",{}],
			  ["execution_error",{"node_id":"3","node_type":"KSampler","exception_type":"torch.OutOfMemoryError","exception_message":"` + f.failWith + `"}]]},"outputs":{}}}`))
			return
		}
		w.Write([]byte(`{"p1":{"status":{"status_str":"success","completed":true,"messages":[]},
		  "outputs":{"9":{"images":[{"filename":"mediagen_00001_.png","subfolder":"","type":"output"}]},
		             "12":{"images":[{"filename":"preview.png","subfolder":"","type":"temp"}]}}}}`))
	case r.URL.Path == "/view":
		if r.URL.Query().Get("filename") != "mediagen_00001_.png" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		var buf bytes.Buffer
		png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 8, 8)))
		w.Write(buf.Bytes())
	case r.URL.Path == "/upload/image":
		file, hdr, err := r.FormFile("image")
		if err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		file.Close()
		f.uploads = append(f.uploads, hdr.Filename)
		w.Write([]byte(`{"name":"` + hdr.Filename + `","subfolder":"","type":"input"}`))
	default:
		http.NotFound(w, r)
	}
}

// setup points mediagen at a fake ComfyUI and a workflow folder holding the
// documented example.
func setup(t *testing.T) (*fake, *tool.Env, string) {
	t.Helper()
	f := &fake{info: objectInfo}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	tmp := t.TempDir()
	dir := filepath.Join(tmp, "workflows")
	os.MkdirAll(dir, 0o755)
	for _, n := range []string{"sdxl-txt2img.json", "sdxl-txt2img.meta.json"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "examples", "comfyui", n))
		if err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, n), b, 0o644)
	}
	t.Setenv("MEDIAGEN_CONFIG", filepath.Join(tmp, "none.toml"))
	t.Setenv("MEDIAGEN_COMFYUI_URL", srv.URL)
	t.Setenv("MEDIAGEN_COMFYUI_WORKFLOWS", dir)
	config.ResetFile()
	out := filepath.Join(tmp, "out")
	env := &tool.Env{Config: &config.Config{OutputDir: out, Timeout: 5 * time.Second}}
	return f, env, dir
}

func call(t *testing.T, env *tool.Env, name, args string) (*tool.Result, error) {
	t.Helper()
	tl, ok := tool.Get(name)
	if !ok {
		t.Fatalf("tool %s not registered", name)
	}
	return tl.Call(context.Background(), env, json.RawMessage(args))
}

func workflowsOf(t *testing.T, res *tool.Result) []workflowView {
	t.Helper()
	return res.Data.(map[string]any)["workflows"].([]workflowView)
}

func TestListReady(t *testing.T) {
	_, env, _ := setup(t)
	res, err := call(t, env, "comfyui_workflows", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	ws := workflowsOf(t, res)
	if len(ws) != 1 || ws[0].Name != "sdxl-txt2img" || ws[0].Status != "ready" {
		t.Fatalf("want one ready workflow, got %+v", ws)
	}
	if ws[0].Inputs[0].Name != "prompt" || !ws[0].Inputs[0].Required {
		t.Errorf("inputs should keep manifest order with prompt first: %+v", ws[0].Inputs)
	}
	if len(ws[0].Needs.Models) != 1 || ws[0].Needs.Models[0] != "sd_xl_base_1.0.safetensors" {
		t.Errorf("needs.models: %+v", ws[0].Needs)
	}
	if ws[0].Settable != nil {
		t.Error("settable is only for a single workflow")
	}
	res, err = call(t, env, "comfyui_workflows", `{"name":"sdxl-txt2img"}`)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, s := range workflowsOf(t, res)[0].Settable {
		if s.Key == "3.steps" {
			found = true
		}
		if s.Key == "3.model" {
			t.Error("linked inputs are not settable")
		}
	}
	if !found {
		t.Error("3.steps should be settable")
	}
}

func TestListMissingModelAndNode(t *testing.T) {
	f, env, dir := setup(t)
	f.info = strings.Replace(objectInfo, `"sd_xl_base_1.0.safetensors", `, `"sdxl/sd_xl_base_1.0.safetensors", `, 1)
	// a second workflow using a custom node the server lacks
	os.WriteFile(filepath.Join(dir, "custom.json"), []byte(`{"1":{"class_type":"VHS_VideoCombine","inputs":{"frame_rate":8}}}`), 0o644)
	// and one saved in the editor's format
	os.WriteFile(filepath.Join(dir, "ui.json"), []byte(`{"nodes":[],"links":[]}`), 0o644)
	res, err := call(t, env, "comfyui_workflows", `{}`)
	if err != nil {
		t.Fatal(err)
	}
	by := map[string]workflowView{}
	for _, w := range workflowsOf(t, res) {
		by[w.Name] = w
	}
	sd := by["sdxl-txt2img"]
	if sd.Status != "missing" || len(sd.Missing) != 1 || sd.Missing[0].Kind != "model" {
		t.Fatalf("sdxl should miss its checkpoint: %+v", sd)
	}
	if len(sd.Missing[0].Similar) != 1 || sd.Missing[0].Similar[0] != "sdxl/sd_xl_base_1.0.safetensors" {
		t.Errorf("similar should find the same file in a subfolder: %+v", sd.Missing[0])
	}
	if !strings.Contains(sd.Missing[0].Hint, "models/checkpoints") {
		t.Errorf("hint should name the folder: %s", sd.Missing[0].Hint)
	}
	if c := by["custom"]; c.Status != "missing" || c.Missing[0].Kind != "node" || c.Missing[0].ClassType != "VHS_VideoCombine" {
		t.Errorf("custom node should be missing: %+v", c)
	}
	if u := by["ui"]; u.Status != "broken" || !strings.Contains(u.Problem, "editor") {
		t.Errorf("editor format should be broken with a reason: %+v", u)
	}

	// running it stops before queueing, naming what is missing
	_, err = call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"x"}}`)
	e := errs.As(err)
	if err == nil || e.Kind != errs.Config || !strings.Contains(e.Message, "1 model file") {
		t.Fatalf("want a config error about a model file, got %v", err)
	}
	if len(f.queued) != 0 {
		t.Error("nothing should be queued when the check fails")
	}
	// a swap with "set" fixes it
	if _, err := call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"x"},"set":{"4.ckpt_name":"sdxl/sd_xl_base_1.0.safetensors"}}`); err != nil {
		t.Fatalf("swapped model should run: %v", err)
	}
}

func TestRun(t *testing.T) {
	f, env, _ := setup(t)
	f.readyAt = 1
	res, err := call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"misty harbour at dawn","width":768},"set":{"3.steps":12},"library":{"tags":["test"]}}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.queued) != 1 {
		t.Fatalf("queued %d", len(f.queued))
	}
	g := f.queued[0]
	node := func(id string) map[string]any { return g[id].(map[string]any)["inputs"].(map[string]any) }
	if node("6")["text"] != "misty harbour at dawn" || node("5")["width"] != 768.0 || node("3")["steps"] != 12.0 {
		t.Errorf("inputs not patched: %v %v %v", node("6"), node("5"), node("3"))
	}
	if node("7")["text"] != "blurry, text, watermark" {
		t.Errorf("default not applied: %v", node("7"))
	}
	if node("3")["seed"] == 156680208700286.0 {
		t.Error("seed should be randomized")
	}
	if len(res.Files) != 1 || !strings.HasSuffix(res.Files[0].Path, ".png") || res.Files[0].Preview == nil {
		t.Fatalf("want one png with a preview (temp preview skipped), got %+v", res.Files)
	}
	if !strings.Contains(filepath.Base(res.Files[0].Path), "misty-harbour") {
		t.Errorf("file name should come from the prompt: %s", res.Files[0].Path)
	}
	seeds := res.Meta["seeds"].(map[string]any)
	if seeds["3.seed"] != int64(node("3")["seed"].(float64)) {
		t.Errorf("meta seeds %v vs queued %v", seeds, node("3")["seed"])
	}
	var sc map[string]any
	b, _ := os.ReadFile(res.Files[0].Sidecar)
	json.Unmarshal(b, &sc)
	if sc["tool"] != "comfyui_run" || sc["graph"] == nil || sc["request"].(map[string]any)["prompt"] != "misty harbour at dawn" {
		t.Errorf("sidecar: %s", b)
	}
	lib := sc["library"].(map[string]any)
	if lib["kind"] != "image" || lib["status"] != "candidate" {
		t.Errorf("library block should keep the manifest's kind and add the caller's tags: %v", lib)
	}
	if tags, _ := lib["tags"].([]any); len(tags) != 1 || tags[0] != "test" {
		t.Errorf("caller tags: %v", lib)
	}
}

func TestRunFixedSeedAndValidation(t *testing.T) {
	f, env, _ := setup(t)
	if _, err := call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"a","seed":42}}`); err != nil {
		t.Fatal(err)
	}
	if s := f.queued[0]["3"].(map[string]any)["inputs"].(map[string]any)["seed"]; s != 42.0 {
		t.Errorf("a seed the caller set must be kept, got %v", s)
	}
	cases := map[string]string{
		`{"workflow":"sdxl-txt2img"}`:                                             "required",
		`{"workflow":"sdxl-txt2img","inputs":{"prompt":"a","colour":1}}`:          "no input named",
		`{"workflow":"sdxl-txt2img","inputs":{"prompt":"a","width":100}}`:         "at least 512",
		`{"workflow":"sdxl-txt2img","inputs":{"prompt":"a","steps":2.5}}`:         "whole number",
		`{"workflow":"sdxl-txt2img","inputs":{"prompt":"a"},"set":{"99.x":1}}`:    "no node",
		`{"workflow":"sdxl-txt2img","inputs":{"prompt":"a"},"set":{"3.model":1}}`: "wired",
		`{"workflow":"nope"}`:                                                "no ComfyUI workflow",
		`{"workflow":"sdxl-txt2img","prompt_id":"x"}`:                        "exactly one",
		`{"graph":{"1":{"class_type":"SaveImage","inputs":{}}},"inputs":{}}`: "inputs only applies",
	}
	for args, want := range cases {
		_, err := call(t, env, "comfyui_run", args)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: want error containing %q, got %v", args, want, err)
		}
	}
}

func TestDryRunAndUpload(t *testing.T) {
	f, env, dir := setup(t)
	os.WriteFile(filepath.Join(dir, "i2i.json"), []byte(`{
	  "10":{"class_type":"LoadImage","inputs":{"image":"placeholder.png"}},
	  "9":{"class_type":"SaveImage","inputs":{"images":["10",0],"filename_prefix":"x"}}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "i2i.meta.json"), []byte(`{"inputs":{"image":{"node":"10","input":"image","type":"image","required":true}}}`), 0o644)
	src := filepath.Join(t.TempDir(), "street.png")
	os.WriteFile(src, []byte("png"), 0o644)

	res, err := call(t, env, "comfyui_run", `{"workflow":"i2i","inputs":{"image":"`+src+`"},"dry_run":true}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.queued) != 0 || len(f.uploads) != 0 {
		t.Error("dry run must not queue or upload")
	}
	if !res.Data.(map[string]any)["check"].(*Report).Ready {
		t.Error("the placeholder image name must not count as missing")
	}
	if _, err := call(t, env, "comfyui_run", `{"workflow":"i2i","inputs":{"image":"`+src+`"}}`); err != nil {
		t.Fatal(err)
	}
	if len(f.uploads) != 1 || f.queued[0]["10"].(map[string]any)["inputs"].(map[string]any)["image"] != "street.png" {
		t.Errorf("image should be uploaded and its name used: uploads %v, graph %v", f.uploads, f.queued[0]["10"])
	}
}

func TestWaitAndCollectLater(t *testing.T) {
	f, env, _ := setup(t)
	f.readyAt = 100
	res, err := call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"a"},"wait_seconds":0}`)
	if err != nil {
		t.Fatal(err)
	}
	if d := res.Data.(map[string]any); d["status"] != "running" || d["prompt_id"] != "p1" || len(res.Files) != 0 {
		t.Fatalf("want running with prompt_id, got %+v", res)
	}
	f.readyAt = 0
	res, err = call(t, env, "comfyui_run", `{"prompt_id":"p1"}`)
	if err != nil || len(res.Files) != 1 {
		t.Fatalf("collect: %v %+v", err, res)
	}
}

func TestFailures(t *testing.T) {
	f, env, _ := setup(t)
	f.failWith = "CUDA out of memory"
	_, err := call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"a"}}`)
	if err == nil || !strings.Contains(err.Error(), "node 3 (KSampler)") || !strings.Contains(strings.Join(errs.As(err).Hints, " "), "lowvram") {
		t.Errorf("execution error should name the node and hint at memory: %v %v", err, errs.As(err).Hints)
	}
	f.failWith = ""
	f.rejectAll = true
	_, err = call(t, env, "comfyui_run", `{"workflow":"sdxl-txt2img","inputs":{"prompt":"a"},"check":false}`)
	e := errs.As(err)
	if err == nil || e.Kind != errs.Validation || !strings.Contains(e.Message, "rejected") {
		t.Errorf("node_errors should become a validation error: %v", err)
	}
}

func TestParseGraphAcceptsPromptBody(t *testing.T) {
	g, err := ParseGraph([]byte(`{"prompt":{"1":{"class_type":"SaveImage","inputs":{}}},"client_id":"x"}`))
	if err != nil || g["1"].ClassType != "SaveImage" {
		t.Fatalf("%v %v", g, err)
	}
	if _, err := ParseGraph([]byte(`{"1":{"inputs":{}}}`)); err == nil {
		t.Error("a node without class_type should be refused")
	}
}

func TestChoicesBothForms(t *testing.T) {
	var info map[string]NodeInfo
	json.Unmarshal([]byte(objectInfo), &info)
	if c, ok := info["CheckpointLoaderSimple"].Choices("ckpt_name"); !ok || len(c) != 2 {
		t.Errorf("old form: %v %v", c, ok)
	}
	if c, ok := info["LoadImage"].Choices("image"); !ok || len(c) != 1 {
		t.Errorf("COMBO form: %v %v", c, ok)
	}
	if _, ok := info["KSampler"].Choices("steps"); ok {
		t.Error("INT is not a combo")
	}
}
