// Package proxyinfo adds tools that describe the servers behind the others.
package proxyinfo

import (
	"context"

	"github.com/pridkett/mediagen/internal/tool"
)

func init() {
	tool.Register(&tool.Tool{
		Name:  "list_models",
		Title: "List model aliases",
		Description: "List the models this key may use, grouped by the mediagen tool they suit, plus the default each " +
			"tool would pick. Pass one as \"model\" to a generation tool. In direct mode ElevenLabs lists only its " +
			"speech models, so music and sound models are missing from the list but still work.",
		Aliases:  []string{"models"},
		Schema:   []byte(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Run: func(ctx context.Context, env *tool.Env, _ tool.Args) (*tool.Result, error) {
			models := []string{}
			servers := []string{}
			var notes []string
			var firstErr error
			for _, c := range env.Clients() {
				m, err := c.Models(ctx)
				if err != nil {
					if firstErr == nil {
						firstErr = err
					}
					notes = append(notes, c.Endpoint().Name+" was left out: "+err.Error())
					continue
				}
				models = append(models, m...)
				servers = append(servers, c.Endpoint().BaseURL)
			}
			if len(servers) == 0 {
				return nil, firstErr
			}
			byTool := map[string][]string{}
			defaults := map[string]string{}
			for _, t := range tool.All() {
				if t.Model == nil {
					continue
				}
				byTool[t.Name] = t.Matching(models)
				if d, err := t.ResolveModel(ctx, env, ""); err == nil {
					defaults[t.Name] = d
				}
			}
			return &tool.Result{Data: map[string]any{
				"mode":     env.Config.Mode,
				"servers":  servers,
				"models":   models,
				"by_tool":  byTool,
				"defaults": defaults,
			}, Notes: notes}, nil
		},
	})
}
