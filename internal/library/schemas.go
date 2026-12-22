package library

import "encoding/json"

// The tools' JSON Schemas. They are the documentation: every field says what
// it does, and enums list the accepted values.

var searchSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "query": {"type": "string", "description": "Words to find, all of which must appear (any order, any case) in the prompt, title, tags, notes, file path, kind, tool or source. Empty: everything that matches the filters."},
    "kind": {"type": "string", "enum": ["image", "music", "sfx", "speech", "other"], "description": "Only this kind of media."},
    "tags": {"type": "array", "items": {"type": "string", "minLength": 1}, "maxItems": 20, "description": "Only items that have every one of these tags (case-insensitive), e.g. [\"region:forest\", \"night\"]."},
    "status": {"type": "string", "enum": ["candidate", "keep", "reject", "replaced", "any"], "description": "Only items with this status. Default: everything except reject and replaced. \"any\" includes those too."},
    "game": {"type": "string", "minLength": 1, "description": "Only items a game already uses (from its manifest), e.g. \"exultimate\"."},
    "unused": {"type": "boolean", "description": "Only items no game uses yet."},
    "tool": {"type": "string", "minLength": 1, "description": "Only items made by this tool, e.g. sound_effect, music_compose, image_generate."},
    "model": {"type": "string", "minLength": 1, "description": "Only items whose model contains this text."},
    "group": {"type": "string", "minLength": 1, "description": "Only items in this group (takes of one idea)."},
    "min_seconds": {"type": "number", "minimum": 0, "description": "Audio at least this long."},
    "max_seconds": {"type": "number", "exclusiveMinimum": 0, "description": "Audio at most this long (items of unknown length are left out)."},
    "min_rating": {"type": "integer", "minimum": 1, "maximum": 5, "description": "Only items rated at least this."},
    "sort": {"type": "string", "enum": ["newest", "oldest", "rating", "name", "longest", "shortest"], "default": "newest", "description": "Order of results."},
    "limit": {"type": "integer", "minimum": 1, "maximum": 500, "default": 20, "description": "Results per page."},
    "offset": {"type": "integer", "minimum": 0, "default": 0, "description": "Skip this many results (for the next page)."},
    "previews": {"type": "boolean", "default": false, "description": "Also return small JPEG previews of the image results (at most 8)."}
  }
}`)

var getSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["id"],
  "properties": {
    "id": {"type": "string", "minLength": 4, "description": "Item id from library_search (12 hex characters, or a unique prefix of at least 4), or the media file's path."},
    "preview": {"type": "boolean", "default": true, "description": "Return a small JPEG preview when the item is an image."}
  }
}`)

var updateSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["id"],
  "properties": {
    "id": {"type": "string", "minLength": 4, "description": "Item id (or unique prefix, or path)."},
    "title": {"type": "string", "maxLength": 200, "description": "Short human name, e.g. \"Song thrush, short phrase\". Empty string clears it."},
    "status": {"type": "string", "enum": ["candidate", "keep", "reject", "replaced"], "description": "candidate = new, not judged yet; keep = good; reject = hidden from searches; replaced = superseded by a better take."},
    "rating": {"type": "integer", "minimum": 0, "maximum": 5, "description": "1 (poor) to 5 (great); 0 clears it."},
    "start": {"type": "number", "minimum": 0, "description": "Seconds into the file where the loop or the sound should begin, for a game's import step (see the plans help topic)."},
    "end": {"type": "number", "minimum": 0, "description": "Seconds into the file where a loop jumps back to start. 0 clears it. library_loop finds both."},
    "notes": {"type": "string", "maxLength": 4000, "description": "Free text, e.g. why it was kept or what to fix. Empty string clears it."},
    "add_tags": {"type": "array", "items": {"type": "string", "minLength": 1, "maxLength": 64}, "maxItems": 50, "description": "Tags to add. Use key:value for facets: region:forest, mood:tense, scene:tavern."},
    "remove_tags": {"type": "array", "items": {"type": "string", "minLength": 1, "maxLength": 64}, "maxItems": 50, "description": "Tags to remove (case-insensitive)."},
    "tags": {"type": "array", "items": {"type": "string", "minLength": 1, "maxLength": 64}, "maxItems": 50, "description": "Replace all tags with these. [] removes every tag. Applied before add_tags and remove_tags."},
    "kind": {"type": "string", "enum": ["image", "music", "sfx", "speech", "other"], "description": "Correct the kind (normally taken from the tool that made it)."},
    "source": {"type": "string", "maxLength": 100, "description": "Where the file came from when mediagen didn't make it: chatgpt, suno, hand-made..."},
    "group": {"type": "string", "maxLength": 100, "description": "Group name tying takes of one idea together, e.g. \"forest-thrush\"."}
  }
}`)

var addSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["path"],
  "properties": {
    "path": {"type": "string", "minLength": 1, "description": "The image or audio file on the machine running mediagen (~ is expanded). Known types: png jpg gif webp mp3 wav ogg opus flac m4a aac."},
    "kind": {"type": "string", "enum": ["image", "music", "sfx", "speech", "other"], "description": "What it is. Required for audio; images default to image."},
    "prompt": {"type": "string", "maxLength": 32000, "description": "The prompt that made it, if any. It is what searches match most."},
    "title": {"type": "string", "maxLength": 200, "description": "Short human name."},
    "tags": {"type": "array", "items": {"type": "string", "minLength": 1, "maxLength": 64}, "maxItems": 50, "description": "Tags, e.g. [\"door\", \"scene:tavern\"]."},
    "source": {"type": "string", "maxLength": 100, "description": "Where it came from: chatgpt, suno, comfyui, hand-made..."},
    "model": {"type": "string", "maxLength": 200, "description": "Model that made it, if known."},
    "notes": {"type": "string", "maxLength": 4000, "description": "Free text."},
    "subdir": {"type": "string", "pattern": "^[A-Za-z0-9._-]+(/[A-Za-z0-9._-]+)*$", "default": "imported", "description": "Folder under the library root to copy the file into when it is outside the library."},
    "move": {"type": "boolean", "default": false, "description": "Move the file into the library instead of copying it."}
  }
}`)

var importSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["manifest"],
  "properties": {
    "manifest": {"type": "string", "minLength": 1, "description": "Path to a game folder's manifest.json (~ is expanded), e.g. ~/Documents/workspace/exultimate/assets/ambience/manifest.json."},
    "game": {"type": "string", "pattern": "^[A-Za-z0-9._-]{1,64}$", "description": "Game name to record. Default: the name of the git checkout the manifest is in."},
    "dry_run": {"type": "boolean", "default": false, "description": "Only report what would be matched and imported; change nothing."}
  }
}`)

var exportSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["ids", "dir"],
  "properties": {
    "ids": {"type": "array", "items": {"type": "string", "minLength": 4}, "minItems": 1, "maxItems": 200, "description": "Items to export: ids from library_search (or unique prefixes, or paths)."},
    "dir": {"type": "string", "minLength": 1, "description": "The game folder to export into (it must exist), e.g. ~/Documents/workspace/realms/assets/sfx. Its manifest.json is created or updated."},
    "pool": {"type": "string", "pattern": "^[A-Za-z0-9._:-]{1,64}$", "description": "Also add the files to this pool in the manifest, e.g. \"tavern\": a set the game rotates through for variety."},
    "name": {"type": "string", "pattern": "^[A-Za-z0-9._-]{1,80}$", "description": "File name stem (no extension) when exporting one item. Default: a slug of the title, else the original name without its timestamp. An item already in the manifest keeps its name."},
    "format": {"type": "string", "enum": ["auto", "keep"], "default": "auto", "description": "auto: audio becomes Opus (library.export.opus_bitrate, default 48k) and images WebP (library.export.webp_quality), using ffmpeg; files already in that format are copied. keep: copy files as they are."},
    "game": {"type": "string", "pattern": "^[A-Za-z0-9._-]{1,64}$", "description": "Game name to record on the items. Default: the git checkout's folder name."},
    "dry_run": {"type": "boolean", "default": false, "description": "Only report the file names and actions; write nothing."}
  }
}`)

var packSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["manifest", "release"],
  "properties": {
    "manifest": {"type": "string", "minLength": 1, "description": "Path to the game folder's manifest.json whose raw takes to pack."},
    "release": {"type": "string", "pattern": "^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$", "description": "Release name, also the zip's name: game, set and revision, e.g. exultimate-ambience-r2."},
    "repo": {"type": "string", "pattern": "^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$", "description": "GitHub repo (OWNER/NAME) that will hold the release. Default: library.release.repo / $MEDIAGEN_RELEASE_REPO."},
    "out_dir": {"type": "string", "minLength": 1, "description": "Where to write the zip. Default: releases/ in the library."}
  }
}`)

var variantSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["id"],
  "properties": {
    "id": {"type": "string", "minLength": 4, "description": "The item to make more takes of (id, unique prefix or path)."},
    "n": {"type": "integer", "minimum": 1, "maximum": 10, "default": 1, "description": "How many takes. Each is a separate, paid provider call."},
    "role": {"type": "string", "enum": ["complement", "replacement"], "default": "complement", "description": "complement: more takes to use beside the original (for variety, e.g. a pool). replacement: candidates to replace it; pick one with library_replace."},
    "prompt": {"type": "string", "minLength": 1, "description": "Use this prompt instead of the stored one."},
    "prompt_add": {"type": "string", "minLength": 1, "description": "Add this to the end of the prompt, e.g. \"slightly higher pitched, more distant\"."},
    "set": {"type": "object", "description": "Fields merged over the stored request, e.g. {\"duration_seconds\": 2, \"prompt_influence\": 0.5}. Same fields as the generating tool."},
    "reference": {"type": "boolean", "default": false, "description": "Images only: send the original to image_edit (or google_image_edit, if a Google tool made it) as a reference image, so the variant keeps its character or style."},
    "dry_run": {"type": "boolean", "default": false, "description": "Only show the tool and request that would be sent; generate nothing."}
  }
}`)

var replaceSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["old", "new"],
  "properties": {
    "old": {"type": "string", "minLength": 4, "description": "The item being replaced; it becomes status \"replaced\" (hidden from searches)."},
    "new": {"type": "string", "minLength": 4, "description": "The better take; it becomes \"keep\" in the same group."},
    "export": {"type": "boolean", "default": false, "description": "Also put the new take into every game manifest that ships the old one, under the same file name (encoded as library_export does)."}
  }
}`)

var loopSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "required": ["id"],
  "properties": {
    "id": {"type": "string", "minLength": 4, "description": "The music to loop (id, unique prefix or path)."},
    "from": {"type": "number", "minimum": 0, "description": "Start the loop here, in seconds (moved by up to a quarter second to land on a note), and find only the end. Default: find both."}
  }
}`)

var planSchema = json.RawMessage(`{
  "type": "object",
  "additionalProperties": false,
  "properties": {
    "game": {"type": "string", "description": "The plan's game, e.g. \"therealms\". Optional when only one plan is set up."},
    "kind": {"type": "string", "enum": ["image", "music", "sfx", "speech", "other"], "description": "Only this group."},
    "id": {"type": "string", "description": "Only this entry."},
    "missing": {"type": "boolean", "description": "Only entries with no usable take (none kept or waiting for review)."}
  }
}`)
