// Package proxyinfo adds tools that describe the upstream itself.
package proxyinfo

import (
	"context"
	"strings"

	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

func init() {
	tool.Register(&tool.Tool{
		Name:  "list_models",
		Title: "List models",
		Description: "List the models available for generation and the default each tool would use (and why). " +
			"Proxy mode: the simple-llm-proxy aliases this key may use, grouped by the tool they suit. " +
			"Direct mode: the image models from OpenAI's and Google's model lists and ElevenLabs' model ids, for whichever keys are set. " +
			"Pass one as \"model\" to a generation tool.",
		Aliases:  []string{"models"},
		Endpoint: "GET /v1/models",
		Schema:   []byte(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Output:   "JSON: mode, models (all), by_tool (models that suit each tool), defaults ({model, why} per tool), errors (per provider, direct mode).",
		Examples: []tool.Example{{Title: "List everything", Args: `{}`}},
		Run: func(ctx context.Context, env *tool.Env, _ tool.Args) (*tool.Result, error) {
			data := map[string]any{"mode": env.Upstream.Mode()}
			var models []string
			if env.Upstream.Direct() {
				problems := map[string]string{}
				endpoints := map[string]string{}
				for _, p := range upstream.DirectProviders {
					endpoints[string(p)] = env.Upstream.Endpoint(p).BaseURL
					if _, err := env.Upstream.Key(p); err != nil {
						problems[string(p)] = "no key set (" + env.Upstream.Endpoint(p).KeyVar + ")"
						continue
					}
					resp, err := env.Upstream.Get(ctx, p, "list models", env.Upstream.ModelsPath(p))
					if err != nil {
						problems[string(p)] = err.Error()
						continue
					}
					ids, err := upstream.ParseModelList(resp.Body)
					if err != nil {
						problems[string(p)] = err.Error()
						continue
					}
					for _, id := range ids {
						if p != upstream.ElevenLabs && !strings.Contains(id, "image") && !strings.Contains(id, "dall-e") && !strings.Contains(id, "nano-banana") {
							continue // OpenAI and Google list every model; keep the image ones
						}
						models = append(models, string(p)+"/"+id)
					}
				}
				data["endpoints"] = endpoints
				if len(problems) > 0 {
					data["errors"] = problems
				}
			} else {
				var err error
				if models, err = env.Upstream.Models(ctx); err != nil {
					return nil, err
				}
				data["proxy"] = env.Upstream.Endpoint(upstream.OpenAI).BaseURL
			}
			byTool := map[string][]string{}
			defaults := map[string]map[string]string{}
			for _, t := range tool.All() {
				if t.Model == nil {
					continue
				}
				byTool[t.Name] = append([]string{}, t.MatchingModels(models)...)
				if m, why, err := t.ResolveModel(ctx, env, ""); err == nil {
					defaults[t.Name] = map[string]string{"model": m, "why": why}
				} else {
					defaults[t.Name] = map[string]string{"model": "", "why": "none: " + err.Error()}
				}
			}
			data["models"] = models
			data["by_tool"] = byTool
			data["defaults"] = defaults
			return &tool.Result{Data: data}, nil
		},
	})
}
