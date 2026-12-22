package proxyinfo

import (
	"context"

	"github.com/pridkett/mediagen/internal/diag"
	"github.com/pridkett/mediagen/internal/tool"
)

func init() {
	tool.Register(&tool.Tool{
		Name:  "check_connection",
		Title: "Check the connection",
		Description: "Diagnose the setup step by step, the same checks as `mediagen doctor`: mode and settings, " +
			"each key, the proxy's /health, that the key is accepted (GET /v1/models), " +
			"and which model every tool would use. Free unless \"live\" is given. Call this first when a generation tool " +
			"fails with a config, auth or network error; each failed check carries hints on how to fix it.",
		Aliases: []string{"check"},
		Schema: []byte(`{"type":"object","additionalProperties":false,"properties":{
  "live":{"type":"array","items":{"type":"string","enum":["sfx","image","image_edit","google_image","google_image_edit","music","speech"]},"uniqueItems":true,
    "description":"Also make tiny real generations, which cost a little: sfx = a 0.5 s sound, image = one low-quality 1024px image (OpenAI), google_image = one 1K image (Google), image_edit and google_image_edit = make an image, then edit it, music = 3 s, speech = one short line (needs MEDIAGEN_DOCTOR_VOICE_ID). Files go to a temp directory. Default: none."}}}`),
		ReadOnly: true,
		Output:   "JSON {ok, checks:[{step, status (ok|fail|warn|skip), message, details, hints}]}.",
		Examples: []tool.Example{{Title: "Free check", Args: `{}`}, {Title: "Plus a real 0.5 s sound", Args: `{"live":["sfx"]}`}},
		Run: func(ctx context.Context, env *tool.Env, args tool.Args) (*tool.Result, error) {
			live := map[string]bool{}
			if l, ok := args["live"].([]any); ok {
				for _, x := range l {
					live[x.(string)] = true
				}
			}
			return &tool.Result{Data: diag.Run(ctx, env, live, "", nil)}, nil
		},
	})
}
