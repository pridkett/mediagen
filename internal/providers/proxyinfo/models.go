// Package proxyinfo adds tools that describe the proxy itself.
package proxyinfo

import (
	"context"

	"github.com/pridkett/mediagen/internal/tool"
)

func init() {
	tool.Register(&tool.Tool{
		Name:  "list_models",
		Title: "List model aliases",
		Description: "List the simple-llm-proxy model aliases this key may use, grouped by the mediagen tool " +
			"they suit, plus the default each tool would pick. Pass one as \"model\" to a generation tool.",
		Aliases:  []string{"models"},
		Schema:   []byte(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Run: func(ctx context.Context, env *tool.Env, _ tool.Args) (*tool.Result, error) {
			models, err := env.Proxy.Models(ctx)
			if err != nil {
				return nil, err
			}
			byTool := map[string][]string{}
			defaults := map[string]string{}
			for _, t := range tool.All() {
				if t.Model == nil {
					continue
				}
				matches := []string{}
				for _, m := range models {
					if t.Model.Match(m) {
						matches = append(matches, m)
					}
				}
				byTool[t.Name] = matches
				if d, err := t.ResolveModel(ctx, env, ""); err == nil {
					defaults[t.Name] = d
				}
			}
			return &tool.Result{Data: map[string]any{
				"proxy":    env.Proxy.BaseURL(),
				"models":   models,
				"by_tool":  byTool,
				"defaults": defaults,
			}}, nil
		},
	})
}
