package cli

const comfyuiText = `# ComfyUI

mediagen can run workflows on a ComfyUI server you run yourself (local
models: SDXL, Flux, video, audio...). You build and tune a workflow in
ComfyUI's editor as usual; mediagen runs it by name, fills in the inputs you
chose to expose, and saves the outputs like every other tool (file, sidecar,
preview, library).

Two tools:

  comfyui_workflows   what's in the workflow folder, and whether this ComfyUI
                      can run each one right now ("ready" or "missing": the
                      custom nodes and model files it lacks, by name)
  comfyui_run         run one by name (or a whole graph), wait, save outputs

  $ mediagen workflows                                   # list + check
  $ mediagen workflows --set name=sdxl-txt2img           # one in detail
  $ mediagen comfy --set workflow=sdxl-txt2img --set inputs.prompt="misty harbour at dawn"
  $ mediagen comfy -p '{"workflow":"sdxl-txt2img","inputs":{"prompt":"misty harbour"},"set":{"3.steps":30}}'

## Setting up

1. Start ComfyUI. mediagen talks to http://127.0.0.1:8188 unless you set
   url under [comfyui] in the config file (or MEDIAGEN_COMFYUI_URL). ComfyUI
   on another machine must be started with --listen. If a login proxy sits
   in front of it, set token (sent as a Bearer token).
2. In ComfyUI, open a workflow that works and use Workflow > Export (API).
   Save the file into the workflow folder as NAME.json. The folder is
   comfyui-workflows next to the config file (~/.config/mediagen/) unless
   you set workflows under [comfyui] (or MEDIAGEN_COMFYUI_WORKFLOWS).
   The editor's normal "Save" format is refused with a hint: it must be the
   API export.
3. Optional but recommended: add NAME.meta.json to give the workflow a title
   and friendly named inputs. Without it, every literal node input can still
   be changed with "set" ("NODE_ID.INPUT").
4. Run mediagen doctor or mediagen workflows to see what is ready.

docs/examples/comfyui/ in the mediagen repository has a working pair
(sdxl-txt2img.json and sdxl-txt2img.meta.json) to copy.

## The manifest (NAME.meta.json)

  {
    "title": "SDXL text to image",
    "description": "Shown to agents in comfyui_workflows.",
    "kind": "image",                 image, music, sfx, speech, video, other
    "inputs": {
      "prompt": {"node": "6", "input": "text", "type": "string", "required": true,
                 "description": "What to draw."},
      "width":  {"node": "5", "input": "width", "type": "integer",
                 "minimum": 512, "maximum": 2048},
      "image":  {"node": "10", "input": "image", "type": "image",
                 "description": "Picture to start from (a local path; uploaded first)."}
    },
    "outputs": ["9"],                node ids to collect (default: every saved file)
    "tags": ["sdxl"]                 added to the library entry of each output
  }

Each input sets one node input. node is the id in the API export; the editor
shows it when you turn on node id badges (Settings > Lite Graph > Node ID badge).
type is string, integer, number, boolean, or image / audio / video / file
for inputs that take a local file (mediagen uploads it to ComfyUI's input
folder and passes the uploaded name). default, enum, minimum and maximum
are checked by mediagen before anything is sent. Unknown fields are errors,
so typos show up in comfyui_workflows as a "broken" workflow.

## The check

Before queueing, mediagen asks ComfyUI for its node list and model files
(GET /object_info) and compares the workflow with it:

  node    a node class ComfyUI doesn't have: a custom node pack is not
          installed (ComfyUI-Manager > Install Missing Custom Nodes)
  model   a model file a loader can't see: download it into the models/
          folder named in the hint, or swap in one you have with "set";
          "similar" lists files the server has with a close name
  choice  some other dropdown value the server doesn't offer

comfyui_run stops with that list instead of queueing a job that would fail
halfway. "check": false skips it. "dry_run": true shows the patched graph and
the check without queueing anything.

## Seeds, waiting, outputs

- Every seed / noise_seed input you did not set gets a new random value, so
  repeated calls make new pictures (ComfyUI otherwise returns its cached
  result). "randomize_seeds": false keeps the exported values. The seeds used
  are in the result and the sidecar.
- comfyui_run waits up to wait_seconds (default 900). If the render is still
  going it returns {"prompt_id", "status": "running"}; call comfyui_run with
  {"prompt_id": "..."} to collect it later.
- Outputs keep ComfyUI's format (png, webp, flac, mp4...). Preview nodes'
  temporary files are used only when the workflow saved nothing else.
- The sidecar holds the inputs, the seeds, the prompt id and the exact graph
  that ran, so a result can be reproduced or the graph pasted back into
  ComfyUI.

## Raw graphs

"graph" takes a whole API-format workflow instead of a name, for one-off runs.
It gets the same check, "set" and seed handling, but has no named inputs.
`
