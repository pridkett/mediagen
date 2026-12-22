// Package guide holds the advice on choosing and using the image tools. The
// CLI shows it as `mediagen help images`; MCP clients, which can't see help
// topics, get the same text from the image_guide tool.
package guide

import (
	"context"

	"github.com/pridkett/mediagen/internal/tool"
)

// Images is the guide's text.
const Images = `# Working with images

You can edit a picture as well as generate one. Every image tool returns a file
path, and the edit tools take file paths, so there's no need to start over: make
a picture, look at the preview, then pass its path to image_edit with the one
thing to change. Each version is a new file, so you can always go back.

# Which tool

Start with image_generate and image_edit (OpenAI). Without a "model" they use
the user's configured model, else GPT Image Sunburst, which is the one for
detail, precise layout and accurate edits. Flare is the faster sibling, for
quick drafts.

Use a Google tool (Nano Banana 3) when you need something the others don't do:

  layers in one call         google_image_generate or google_image_edit
  edit one layer, keep alpha google_image_edit
  2K/4K/8K enlargement       google_image_upscale (nothing else changes)

Both do transparent backgrounds, masks, reference images and SVG.
The Google tools need a Google key, or a Gemini image alias on the proxy;
list_models shows whether they can be used here.

# Editing

  - One change per call. Say what to change, then what must stay the same:
    "Add a lit lantern left of the door. Keep the door, wall and pixel art
    style exactly as they are."
  - Pass the latest version's path in "images". If the picture drifts after
    several edits, repeat what must stay, or go back to an earlier version.
  - With several images, give each a job by number: "the character from image
    1 in the armour from image 2".
  - To limit an edit to one area, pass a mask. The two are opposites:
      image_edit         transparent pixels are repainted
      google_image_edit  white pixels are repainted, black ones kept
    image_edit also takes "markup": marks drawn on a transparent PNG.
  - A different take of the same idea, rather than a change: library_variant.
    With "reference" it keeps the character or style.

# Layers in one call (Nano Banana 3 only)

One call can return a scene as 3 to 6 layers: a backdrop, then transparent
PNGs, all the size of the full picture and lined up, so they stack as they are.
Useful for parallax, animation, and swapping one element.

New scene, with google_image_generate:

  {"prompt": "A harbour tavern at dusk as 4 separate full-canvas layers:
    the sky and sea; the tavern; the pier with barrels; a fisherman in front.
    Keep every element at its exact position and scale. Don't re-center,
    enlarge or crop any layer.",
   "aspect_ratio": "16:9", "image_size": "2K", "output_format": "png",
   "thinking_level": "high"}

An existing picture, with google_image_edit: the same fields, "images" with its
path, and a prompt such as "Decompose this picture into 3 full-canvas registered
layers: the background with the figures removed and filled in, the keeper, and
the counter."

Leave "background" out for both; "transparent" would make the backdrop
transparent too. Each layer is saved as its own file, numbered from the back.
The model decides how it splits things, so look at the previews.

To change one layer, pass just that file to google_image_edit with "background":
"transparent": "Turn the brass lantern to green copper. Keep the silhouette,
position and transparency." Then stack the files again, back to front, in the
game or with an image tool; mediagen doesn't flatten layers.

# Layers with image_edit (OpenAI)

Make the full scene first, then one image_edit call per layer, each on the full
scene and with "size" set to the scene's size:

  - Backdrop, "background": "opaque": "Remove the tavern, the pier and the
    fisherman. Fill in what was behind them. Keep everything else as it is."
  - Every other layer, "background": "transparent": "Isolate only the
    fisherman. Keep him at exactly the same position and size on the same full
    canvas; do not re-center, enlarge or crop. Hard, crisp edges: no glow, haze
    or shadow around him."

Then change single layers the same way. Without the line about edges, a figure
holding a light can come back with a glow painted around it.

# Transparency and text

  - Set "background": "transparent" with png. Don't ask for "transparent" or a
    "checkerboard" in the prompt: that can get you a drawn checkerboard.
  - Put words to render in quotes, say where they go, and check the spelling
    in the result.`

func init() {
	tool.Register(&tool.Tool{
		Name:  "image_guide",
		Title: "Guide to the image tools",
		Description: "How to get the most from the image tools: which one to pick, editing a picture step by step, splitting " +
			"a scene into layers and changing one of them, masks, transparency and text. Read it once before image work that " +
			"takes more than a single picture. Free and local.",
		Schema:   []byte(`{"type":"object","additionalProperties":false,"properties":{}}`),
		ReadOnly: true,
		Output:   "JSON {guide}: the text of `mediagen help images`.",
		Examples: []tool.Example{{Title: "Read it", Args: `{}`}},
		Run: func(context.Context, *tool.Env, tool.Args) (*tool.Result, error) {
			return &tool.Result{Data: map[string]string{"guide": Images}}, nil
		},
	})
}
