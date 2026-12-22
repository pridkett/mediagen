package library

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "github.com/pridkett/mediagen/internal/providers/google"
)

func writeWAV(t *testing.T, path string, seconds float64) {
	t.Helper()
	rate := 8000
	data := make([]byte, int(seconds*float64(rate))*2)
	var b bytes.Buffer
	b.WriteString("RIFF")
	binary.Write(&b, binary.LittleEndian, uint32(36+len(data)))
	b.WriteString("WAVEfmt ")
	for _, v := range []any{uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16)} {
		binary.Write(&b, binary.LittleEndian, v)
	}
	b.WriteString("data")
	binary.Write(&b, binary.LittleEndian, uint32(len(data)))
	b.Write(data)
	mustWrite(t, path, b.Bytes())
}

func writePNG(t *testing.T, path string, w, h int) {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, b.Bytes())
}

func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func writeJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, _ := json.MarshalIndent(v, "", "  ")
	mustWrite(t, path, b)
}

// fixture builds a small library: two sounds for one game, an image for
// another, and a media file with no sidecar.
func fixture(t *testing.T) string {
	root := t.TempDir()
	writeWAV(t, filepath.Join(root, "realms/sfx/door.wav"), 1.5)
	writeJSON(t, filepath.Join(root, "realms/sfx/door.json"), map[string]any{
		"tool": "sound_effect", "file": "door.wav", "created": "2026-12-10T10:00:00Z",
		"request":  map[string]any{"text": "old wooden door creaking open", "duration_seconds": 1.5},
		"response": map[string]any{"model": "eleven_text_to_sound_v2"},
	})
	writeWAV(t, filepath.Join(root, "realms/sfx/coin.wav"), 0.25)
	writeJSON(t, filepath.Join(root, "realms/sfx/coin.json"), map[string]any{
		"tool": "sound_effect", "file": "coin.wav", "created": "2026-12-11T10:00:00Z",
		"request": map[string]any{"text": "coin pickup, retro 8-bit"},
	})
	writePNG(t, filepath.Join(root, "exult/keeper.png"), 40, 30)
	writeJSON(t, filepath.Join(root, "exult/keeper.json"), map[string]any{
		"tool": "image_generate", "file": "keeper.png", "created": "2026-12-12T10:00:00Z",
		"request": map[string]any{"prompt": "lighthouse keeper portrait", "model": "gpt-image-1"},
	})
	writePNG(t, filepath.Join(root, "stray.png"), 4, 4)
	return root
}

func TestScanAndProbe(t *testing.T) {
	root := fixture(t)
	l, rep, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Items != 3 || rep.New != 3 || rep.Hashed != 3 {
		t.Fatalf("first scan: %+v", rep)
	}
	if len(rep.Untracked) != 1 || rep.Untracked[0] != "stray.png" {
		t.Fatalf("untracked: %v", rep.Untracked)
	}
	door, err := l.Get("door.wav")
	if err != nil {
		t.Fatal(err)
	}
	if door.Kind != "sfx" || door.Seconds != 1.5 || door.Prompt != "old wooden door creaking open" || door.Model != "eleven_text_to_sound_v2" {
		t.Fatalf("door: %+v", door)
	}
	keeper, _ := l.Get("keeper.png")
	if keeper.Kind != "image" || keeper.Width != 40 || keeper.Height != 30 || keeper.Model != "gpt-image-1" {
		t.Fatalf("keeper: %+v", keeper)
	}
	// second open reuses the cache: nothing hashed
	_, rep, err = Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Hashed != 0 || rep.New != 0 || rep.Items != 3 {
		t.Fatalf("cached scan: %+v", rep)
	}
	// a removed file is dropped
	os.Remove(filepath.Join(root, "realms/sfx/coin.wav"))
	_, rep, _ = Open(root)
	if rep.Removed != 1 || rep.Items != 2 {
		t.Fatalf("after removal: %+v", rep)
	}
}

func TestSearch(t *testing.T) {
	l, _, err := Open(fixture(t))
	if err != nil {
		t.Fatal(err)
	}
	ids := func(items []*Item) string {
		var s []string
		for _, it := range items {
			s = append(s, filepath.Base(it.Path))
		}
		return strings.Join(s, ",")
	}
	for _, c := range []struct {
		q    Query
		want string
	}{
		{Query{}, "keeper.png,coin.wav,door.wav"},
		{Query{Text: "DOOR creak"}, "door.wav"},
		{Query{Text: "door pixel"}, ""},
		{Query{Kind: "sfx", Sort: "longest"}, "door.wav,coin.wav"},
		{Query{MaxSeconds: 1}, "coin.wav"},
		{Query{Text: "realms"}, "coin.wav,door.wav"},
		{Query{Limit: 1, Offset: 1}, "coin.wav"},
	} {
		got, _ := l.Search(c.q)
		if ids(got) != c.want {
			t.Errorf("%+v: got %q, want %q", c.q, ids(got), c.want)
		}
	}
}

func TestUpdateKeepsSidecar(t *testing.T) {
	root := fixture(t)
	l, _, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	door, _ := l.Get("door.wav")
	keep, four := "keep", 4
	if _, err := l.Update(door.ID[:6], Patch{Status: &keep, Rating: &four, AddTags: []string{"door", "region:tavern", "wood"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Update(door.ID, Patch{RemoveTags: []string{"WOOD"}}); err != nil {
		t.Fatal(err)
	}
	side := filepath.Join(root, "realms/sfx/door.json")
	b, _ := os.ReadFile(side)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if m["tool"] != "sound_effect" || m["request"].(map[string]any)["duration_seconds"] != 1.5 {
		t.Fatalf("sidecar lost fields: %s", b)
	}
	lib := m["library"].(map[string]any)
	if lib["id"] != door.ID || lib["status"] != "keep" || lib["rating"] != 4.0 || len(lib["tags"].([]any)) != 2 {
		t.Fatalf("library block: %v", lib)
	}
	// reopened from disk, and rejected items hide from searches
	l, _, _ = Open(root)
	got, _ := l.Search(Query{Tags: []string{"region:tavern"}})
	if len(got) != 1 {
		t.Fatalf("tag search: %d", len(got))
	}
	reject := "reject"
	l.Update(door.ID, Patch{Status: &reject})
	if got, _ := l.Search(Query{Text: "door"}); len(got) != 0 {
		t.Fatal("rejected item still found")
	}
	if got, _ := l.Search(Query{Text: "door", Status: "any"}); len(got) != 1 {
		t.Fatal("status any should show it")
	}
	bad := "great"
	if _, err := l.Update(door.ID, Patch{Status: &bad}); err == nil {
		t.Fatal("bad status accepted")
	}
	if _, err := l.Update(door.ID, Patch{AddTags: []string{"-nope"}}); err == nil {
		t.Fatal("bad tag accepted")
	}
}

func TestAdd(t *testing.T) {
	root := fixture(t)
	l, _, _ := Open(root)
	ext := filepath.Join(t.TempDir(), "creak.wav")
	writeWAV(t, ext, 2)
	if _, _, err := l.Add(ext, AddOptions{}); err == nil {
		t.Fatal("audio without a kind accepted")
	}
	it, copied, err := l.Add(ext, AddOptions{Kind: "sfx", Title: "Creak", Tags: []string{"door"}, Source: "hand-made"})
	if err != nil {
		t.Fatal(err)
	}
	if !copied || it.RelPath != filepath.Join("imported", "creak.wav") || it.Meta.Source != "hand-made" || it.Meta.ID != it.ID {
		t.Fatalf("added: copied=%v %+v", copied, it)
	}
	if _, err := os.Stat(ext); err != nil {
		t.Fatal("copy removed the original")
	}
	// a file inside the root is indexed where it is
	it, copied, err = l.Add(filepath.Join(root, "stray.png"), AddOptions{})
	if err != nil || copied || it.Kind != "image" {
		t.Fatalf("stray: %v %v %+v", err, copied, it)
	}
	if _, _, err := l.Add(filepath.Join(root, "stray.png"), AddOptions{}); err == nil {
		t.Fatal("added twice")
	}
	// another extension with the same stem can't share the sidecar
	writePNG(t, filepath.Join(root, "stray.webp"), 2, 2)
	if _, _, err := l.Add(filepath.Join(root, "stray.webp"), AddOptions{}); err == nil || !strings.Contains(err.Error(), "belongs to") {
		t.Fatalf("shared stem: %v", err)
	}
	_, rep, _ := Open(root)
	if rep.Items != 5 {
		t.Fatalf("items after add: %+v", rep)
	}
}

func TestOggSeconds(t *testing.T) {
	// a minimal Ogg Opus stream: OpusHead page, then a last page whose
	// granule is 48000*2 + pre-skip
	page := func(granule uint64, payload []byte) []byte {
		var b bytes.Buffer
		b.WriteString("OggS")
		b.WriteByte(0)
		b.WriteByte(0)
		binary.Write(&b, binary.LittleEndian, granule)
		b.Write(make([]byte, 12))
		b.WriteByte(1)
		b.WriteByte(byte(len(payload)))
		b.Write(payload)
		return b.Bytes()
	}
	head := append([]byte("OpusHead\x01\x01"), 0x38, 0x01) // pre-skip 312
	head = append(head, make([]byte, 7)...)
	data := append(page(0, head), page(96000+312, []byte{0})...)
	path := filepath.Join(t.TempDir(), "x.opus")
	mustWrite(t, path, data)
	if p := ProbeFile(path); p.Seconds != 2 {
		t.Fatalf("seconds = %v", p.Seconds)
	}
}

func TestReferenceVariantStaysWithItsProvider(t *testing.T) {
	l := &Library{}
	it := &Item{Path: "/x/fox.png"}
	it.Kind, it.Tool, it.Prompt = "image", "google_image_generate", "a fox"
	it.Request = map[string]any{"prompt": "a fox", "model": "gemini-nano-banana-3", "aspect_ratio": "16:9", "n": 1.0}
	tl, req, err := l.Plan(it, VariantOptions{Reference: true, PromptAdd: "at night"})
	if err != nil {
		t.Fatal(err)
	}
	if tl.Name != "google_image_edit" || req["prompt"] != "a fox, at night" || req["aspect_ratio"] != "16:9" || req["model"] != "gemini-nano-banana-3" {
		t.Errorf("%s %v", tl.Name, req)
	}
}
