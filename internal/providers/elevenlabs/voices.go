package elevenlabs

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/url"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
	"github.com/pridkett/mediagen/internal/upstream"
)

//go:embed schemas/list_voices.json
var voicesSchema []byte

// voice is what helps choose a voice. ElevenLabs returns much more (samples,
// sharing, settings), which would only fill an agent's context.
type voice struct {
	VoiceID     string            `json:"voice_id"`
	Name        string            `json:"name"`
	Category    string            `json:"category,omitempty"`
	Description string            `json:"description,omitempty"`
	Labels      map[string]string `json:"labels,omitempty"`
	PreviewURL  string            `json:"preview_url,omitempty"`
}

type voicePage struct {
	Voices        []voice `json:"voices"`
	HasMore       bool    `json:"has_more"`
	NextPageToken string  `json:"next_page_token,omitempty"`
	TotalCount    *int    `json:"total_count,omitempty"`
}

func init() {
	tool.Register(&tool.Tool{
		Name:  "list_voices",
		Title: "List voices (ElevenLabs)",
		Description: "Find a voice_id for speech: search the ElevenLabs account's voices by text, gender, age, accent, language " +
			"or use case (directly, or through a simple-llm-proxy). Each voice comes with its labels, a description and a " +
			"preview_url to listen to. The public Voice Library is not searched. Free: no audio is generated.",
		Aliases:  []string{"voices"},
		Provider: upstream.ElevenLabs,
		Endpoint: "GET /v2/voices",
		Schema:   voicesSchema,
		ReadOnly: true,
		Output:   "JSON: voices (voice_id, name, category, description, labels, preview_url), has_more, next_page_token, total_count.",
		Examples: []tool.Example{
			{Title: "British narrators", Args: `{"search":"narrator","accent":"british"}`},
			{Title: "Everything, 100 at a time", Args: `{"page_size":100,"sort":"name"}`},
		},
		Run: listVoices,
	})
}

func listVoices(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
	q := url.Values{}
	for k, v := range args.Without("model") {
		if list, ok := v.([]any); ok {
			for _, item := range list {
				q.Add(k, fmt.Sprint(item))
			}
			continue
		}
		q.Set(k, fmt.Sprint(v))
	}
	if !env.Upstream.Direct() {
		// Voices belong to an account, so search the one speech will use.
		model := args.String("model")
		if model == "" {
			model = config.Raw("MEDIAGEN_SPEECH_MODEL")
		}
		if model != "" {
			q.Set("model", model)
		}
	}
	resp, err := env.Upstream.GetQuery(ctx, upstream.ElevenLabs, "list voices", "/v2/voices", q)
	if err != nil {
		return nil, err
	}
	var page voicePage
	if err := json.Unmarshal(resp.Body, &page); err != nil || page.Voices == nil {
		e := errs.New(errs.Upstream, "the voice list was not JSON in a known shape").
			With("content_type", resp.ContentType)
		if !env.Upstream.Direct() {
			// Proxies without this route answer with their web UI.
			e.Hint("this simple-llm-proxy probably predates GET /v2/voices; update it")
		}
		return nil, e
	}
	res := &tool.Result{Data: page}
	switch {
	case len(page.Voices) == 0:
		res.Notes = append(res.Notes, "no voices matched; try a single search word or fewer filters")
	case page.HasMore:
		res.Notes = append(res.Notes, "more voices match; pass next_page_token for the next page, or narrow the search")
	}
	return res, nil
}
