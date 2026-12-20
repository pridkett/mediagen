package comfyui

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// Missing is one thing a workflow needs that the server doesn't have.
type Missing struct {
	Kind      string   `json:"kind"` // node, model or choice
	Node      string   `json:"node"`
	ClassType string   `json:"class_type"`
	Input     string   `json:"input,omitempty"`
	Value     string   `json:"value,omitempty"`
	Similar   []string `json:"similar,omitempty"` // files the server does have that look close
	Hint      string   `json:"hint"`
}

// Needs lists what a workflow uses, whether or not the server has it.
type Needs struct {
	Nodes  []string `json:"nodes"`            // node classes
	Models []string `json:"models,omitempty"` // model files, by loader input
}

// Report is the outcome of checking a workflow against a server.
type Report struct {
	Ready   bool      `json:"ready"`
	Missing []Missing `json:"missing,omitempty"`
}

// modelExt are file endings of model weights.
var modelExt = []string{".safetensors", ".ckpt", ".pt", ".pth", ".bin", ".gguf", ".sft", ".onnx"}

// modelInput are input-name fragments used by model loaders.
var modelInput = []string{"ckpt", "lora", "vae", "unet", "clip", "model", "upscale", "control", "ipadapter", "style", "embedding", "gligen", "diffusion"}

func looksLikeModel(input, value string) bool {
	lv := strings.ToLower(value)
	for _, e := range modelExt {
		if strings.HasSuffix(lv, e) {
			return true
		}
	}
	li := strings.ToLower(input)
	for _, k := range modelInput {
		if strings.Contains(li, k) && strings.Contains(lv, ".") {
			return true
		}
	}
	return false
}

// NeedsOf lists the node classes and model files a graph uses.
func NeedsOf(g Graph) Needs {
	classes := map[string]bool{}
	models := map[string]bool{}
	for _, n := range g {
		classes[n.ClassType] = true
		for in, v := range n.Inputs {
			if s, ok := v.(string); ok && looksLikeModel(in, s) {
				models[s] = true
			}
		}
	}
	return Needs{Nodes: sortedKeys(classes), Models: sortedKeys(models)}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Check compares a graph with what the server has loaded. skip holds
// "node.input" keys whose value is supplied at run time (uploaded files), so
// a placeholder file name in the export is not reported.
func Check(g Graph, info map[string]NodeInfo, skip map[string]bool) Report {
	var missing []Missing
	seenClass := map[string]bool{}
	for _, id := range g.IDs() {
		n := g[id]
		ni, ok := info[n.ClassType]
		if !ok {
			if !seenClass[n.ClassType] {
				seenClass[n.ClassType] = true
				missing = append(missing, Missing{Kind: "node", Node: id, ClassType: n.ClassType,
					Hint: fmt.Sprintf("install the custom node pack that provides %q (ComfyUI-Manager > Install Missing Custom Nodes finds it), then restart ComfyUI", n.ClassType)})
			}
			continue
		}
		for _, in := range sortedInputs(n.Inputs) {
			if skip[id+"."+in] {
				continue
			}
			s, ok := n.Inputs[in].(string)
			if !ok {
				continue
			}
			choices, isCombo := ni.Choices(in)
			if !isCombo || len(choices) == 0 || contains(choices, s) {
				continue
			}
			m := Missing{Node: id, ClassType: n.ClassType, Input: in, Value: s, Similar: similar(s, choices)}
			switch {
			case looksLikeModel(in, s):
				m.Kind = "model"
				m.Hint = fmt.Sprintf("download %s into the ComfyUI models folder this loader reads (%s), or pick one it has", s, folderFor(n.ClassType, in))
			case strings.HasPrefix(n.ClassType, "Load"):
				m.Kind = "choice"
				m.Hint = "this loader expects a file in ComfyUI's input folder; give it as a file input or upload it first"
			default:
				m.Kind = "choice"
				m.Hint = fmt.Sprintf("%q is not one of the values %s accepts here (a newer or older node version?)", s, n.ClassType)
			}
			missing = append(missing, m)
		}
	}
	return Report{Ready: len(missing) == 0, Missing: missing}
}

func sortedInputs(m map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// similar returns up to five choices that share the file's base name or a
// good part of it: the same model in another folder, or another version.
func similar(want string, choices []string) []string {
	base := strings.ToLower(path.Base(strings.ReplaceAll(want, `\`, "/")))
	stem := strings.TrimSuffix(base, path.Ext(base))
	if len(stem) > 12 {
		stem = stem[:12]
	}
	var out []string
	for _, c := range choices {
		lc := strings.ToLower(path.Base(strings.ReplaceAll(c, `\`, "/")))
		if lc == base || (stem != "" && strings.Contains(lc, stem)) {
			out = append(out, c)
			if len(out) == 5 {
				break
			}
		}
	}
	return out
}

// folderFor guesses the models/ subfolder a loader reads, for hints.
func folderFor(class, input string) string {
	l := strings.ToLower(class + " " + input)
	switch {
	case strings.Contains(l, "lora"):
		return "models/loras"
	case strings.Contains(l, "vae"):
		return "models/vae"
	case strings.Contains(l, "upscale"):
		return "models/upscale_models"
	case strings.Contains(l, "controlnet"), strings.Contains(l, "control_net"):
		return "models/controlnet"
	case strings.Contains(l, "unet"), strings.Contains(l, "diffusion"):
		return "models/diffusion_models"
	case strings.Contains(l, "clip_vision"):
		return "models/clip_vision"
	case strings.Contains(l, "clip"):
		return "models/text_encoders"
	case strings.Contains(l, "ckpt"), strings.Contains(l, "checkpoint"):
		return "models/checkpoints"
	}
	return "see the node's documentation"
}
