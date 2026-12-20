package comfyui

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// Health is the ComfyUI step of `mediagen doctor`.
type Health struct {
	Status  string // ok, warn or skip
	Message string
	Details map[string]any
	Hints   []string
}

// Doctor checks the ComfyUI server and the workflow folder. ComfyUI is
// optional, so nothing here is a failure: an unset, unreachable server is a
// skip or a warning.
func Doctor(ctx context.Context, timeout time.Duration) Health {
	dir := Dir()
	_, dirErr := os.Stat(dir)
	configured := config.Raw("MEDIAGEN_COMFYUI_URL") != "" || dirErr == nil
	c, err := NewClient(timeout)
	if err != nil {
		e := errs.As(err)
		return Health{Status: "warn", Message: "comfyui: " + e.Message, Hints: e.Hints}
	}
	if timeout <= 0 || timeout > 10*time.Second {
		c.Timeout = 10 * time.Second
	}
	det := map[string]any{"server": c.Base, "folder": dir}
	info, err := c.ObjectInfo(ctx)
	if err != nil {
		if !configured {
			return Health{Status: "skip", Message: "comfyui: not set up (no server at " + c.Base + ", no workflow folder)", Details: det,
				Hints: []string{"optional: `mediagen help comfyui` explains how to run your own ComfyUI workflows"}}
		}
		e := errs.As(err)
		return Health{Status: "warn", Message: "comfyui: " + e.Message, Details: det, Hints: e.Hints}
	}
	flows, err := Load(dir)
	if err != nil {
		e := errs.As(err)
		return Health{Status: "warn", Message: "comfyui: " + e.Message, Details: det, Hints: e.Hints}
	}
	ready, missing, broken := 0, map[string]int{}, []string{}
	for _, w := range flows {
		if w.Problem != "" {
			broken = append(broken, w.Name+": "+w.Problem)
			continue
		}
		rep := Check(w.Graph, info, fileKeys(w.Manifest))
		if rep.Ready {
			ready++
		} else {
			missing[w.Name] = len(rep.Missing)
		}
	}
	det["node_classes"] = len(info)
	det["workflows"] = len(flows)
	msg := fmt.Sprintf("comfyui: %s answered (%d node classes); %d workflows, %d ready", c.Base, len(info), len(flows), ready)
	h := Health{Status: "ok", Message: msg, Details: det}
	if len(missing) > 0 || len(broken) > 0 {
		h.Status = "warn"
		if len(missing) > 0 {
			det["missing"] = missing
		}
		if len(broken) > 0 {
			det["broken"] = broken
		}
		h.Hints = append(h.Hints, "`mediagen workflows` lists what each workflow is missing and how to get it")
	}
	if len(flows) == 0 {
		h.Hints = append(h.Hints, "no workflows in "+dir+": in ComfyUI use Workflow > Export (API) and save NAME.json there")
	}
	return h
}
