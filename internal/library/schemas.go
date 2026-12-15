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
