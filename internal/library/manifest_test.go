package library

import (
	"archive/zip"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// game makes a fake game checkout with one media folder.
func game(t *testing.T, name string) string {
	t.Helper()
	root := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "assets", "sfx")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readJSON(t *testing.T, path string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return m
}

func TestImport(t *testing.T) {
	root := fixture(t)
	l, _, _ := Open(root)
	door, _ := l.Get("door.wav")
	dir := game(t, "exultimate")
	writeWAV(t, filepath.Join(dir, "thrush.wav"), 1)
	writeJSON(t, filepath.Join(dir, "manifest.json"), map[string]any{
		"source": map[string]any{"repo": "o/r", "release": "ex-sfx-r1"},
		"model":  "eleven_text_to_sound_v3", "tool": "mediagen sound_effect", "custom": "kept",
		"clips": []any{
			map[string]any{"file": "door.opus", "raw_sha256": door.SHA256, "scene": "tavern"},
			map[string]any{"file": "thrush.wav", "prompt": "a song thrush", "region": "forest", "volume": 0.5},
			map[string]any{"file": "gone.opus", "prompt": "lost"},
		},
	})
	before, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	rep, err := l.Import(filepath.Join(dir, "manifest.json"), "", false)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Game != "exultimate" || len(rep.Matched) != 1 || rep.Matched[0].By != "raw_sha256" || len(rep.Imported) != 1 || len(rep.Missing) != 1 {
		t.Fatalf("report: %+v", rep)
	}
	after, _ := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if string(before) != string(after) {
		t.Fatal("import changed the game's manifest")
	}
	door, _ = l.Get(door.ID)
	if len(door.Meta.UsedIn) != 1 || door.Meta.UsedIn[0] != (Use{Game: "exultimate", Manifest: "assets/sfx/manifest.json", File: "door.opus", Path: filepath.Join(dir, "manifest.json")}) {
		t.Fatalf("door used_in: %+v", door.Meta.UsedIn)
	}
	th, err := l.Get(rep.Imported[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if th.Kind != "sfx" || th.Prompt != "a song thrush" || th.Model != "eleven_text_to_sound_v3" ||
		!hasTag(th.Meta.Tags, "region:forest") || !hasTag(th.Meta.Tags, "volume:0.5") ||
		!strings.HasPrefix(th.RelPath, filepath.Join("imported", "exultimate")) {
		t.Fatalf("imported item: %+v", th)
	}
	// a second import links instead of copying again
	rep, err = l.Import(filepath.Join(dir, "manifest.json"), "", false)
	if err != nil || len(rep.Imported) != 0 || len(rep.Matched) != 2 {
		t.Fatalf("second import: %v %+v", err, rep)
	}
	if got, _ := l.Search(Query{Game: "exultimate"}); len(got) != 2 {
		t.Fatalf("game search: %d", len(got))
	}
}

func TestExportAndPack(t *testing.T) {
	root := fixture(t)
	l, _, _ := Open(root)
	door, _ := l.Get("door.wav")
	keeper, _ := l.Get("keeper.png")
	title := "Old Door, creaking!"
	l.Update(door.ID, Patch{Title: &title})
	dir := game(t, "realms")
	ctx := context.Background()

	// a manifest that already exists keeps its unknown fields
	writeJSON(t, filepath.Join(dir, "manifest.json"), map[string]any{"custom": "kept",
		"clips": []any{map[string]any{"file": "old-door-creaking.wav", "note": "someone else's"}}})
	rep, err := l.Export(ctx, []string{door.ID, keeper.ID[:6]}, ExportOptions{Dir: dir, Pool: "tavern", Format: "keep"}, Encoder{})
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Files) != 2 || rep.Files[0].File != "old-door-creaking-2.wav" || rep.Files[1].File != "keeper.png" || rep.Game != "realms" {
		t.Fatalf("export: %+v", rep)
	}
	m := readJSON(t, filepath.Join(dir, "manifest.json"))
	clips := m["clips"].([]any)
	if m["custom"] != "kept" || len(clips) != 3 {
		t.Fatalf("manifest: %v", m)
	}
	c := clips[1].(map[string]any)
	if c["id"] != door.ID || c["raw_sha256"] != door.SHA256 || c["prompt"] != door.Prompt || c["seconds"] != 1.5 || c["title"] != title {
		t.Fatalf("clip: %v", c)
	}
	if pools := m["pools"].(map[string]any)["tavern"].([]any); len(pools) != 2 {
		t.Fatalf("pools: %v", m["pools"])
	}
	door, _ = l.Get(door.ID)
	if len(door.Meta.UsedIn) != 1 || door.Meta.UsedIn[0].Game != "realms" {
		t.Fatalf("used_in: %+v", door.Meta.UsedIn)
	}
	// exporting again leaves the file alone
	rep, err = l.Export(ctx, []string{door.ID}, ExportOptions{Dir: dir, Format: "keep"}, Encoder{})
	if err != nil || rep.Files[0].Action != "unchanged" {
		t.Fatalf("re-export: %v %+v", err, rep)
	}
	// export into the library itself is refused
	if _, err := l.Export(ctx, []string{door.ID}, ExportOptions{Dir: root, Format: "keep"}, Encoder{}); err == nil {
		t.Fatal("export into the library accepted")
	}

	out := t.TempDir()
	pr, err := l.Pack(filepath.Join(dir, "manifest.json"), "realms-sfx-r1", "o/r", out)
	if err != nil {
		t.Fatal(err)
	}
	if pr.Files != 2 || len(pr.Missing) != 1 || !strings.Contains(pr.Upload, "--repo o/r") {
		t.Fatalf("pack: %+v", pr)
	}
	zr, err := zip.OpenReader(pr.Zip)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	zr.Close()
	if strings.Join(names, ",") != "raw/door.wav,raw/keeper.png,manifest.json" {
		t.Fatalf("zip: %v", names)
	}
	src := readJSON(t, filepath.Join(dir, "manifest.json"))["source"].(map[string]any)
	if src["sha256"] != pr.SHA256 || src["release"] != "realms-sfx-r1" || src["repo"] != "o/r" {
		t.Fatalf("source: %v", src)
	}
}

func TestExportEncodes(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	if out, _ := exec.Command("ffmpeg", "-hide_banner", "-encoders").Output(); !strings.Contains(string(out), "libwebp") {
		t.Skip("this ffmpeg can't write WebP (Homebrew's is built without libwebp)")
	}
	l, _, _ := Open(fixture(t))
	dir := game(t, "realms")
	rep, err := l.Export(context.Background(), []string{"door.wav", "keeper.png"}, ExportOptions{Dir: dir}, Encoder{FFmpeg: "ffmpeg", OpusBitrate: "48k", WebPQuality: 80})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Files[0].File != "door.opus" || rep.Files[0].Encoded != "opus" || rep.Files[1].File != "keeper.webp" {
		t.Fatalf("export: %+v", rep)
	}
	if p := ProbeFile(filepath.Join(dir, "door.opus")); p.Seconds < 1.4 || p.Seconds > 1.6 {
		t.Fatalf("opus length %v", p.Seconds)
	}
	if p := ProbeFile(filepath.Join(dir, "keeper.webp")); p.Width != 40 {
		t.Fatalf("webp size %+v", p)
	}
}

func TestReplaceExports(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	root := fixture(t)
	l, _, _ := Open(root)
	dir := game(t, "realms")
	ctx := context.Background()
	enc := Encoder{FFmpeg: "ffmpeg", OpusBitrate: "48k", WebPQuality: 80}
	if _, err := l.Export(ctx, []string{"door.wav"}, ExportOptions{Dir: dir, Pool: "door"}, enc); err != nil {
		t.Fatal(err)
	}
	door, _ := l.Get("door.wav")
	coin, _ := l.Get("coin.wav")
	rep, err := l.Replace(ctx, door.ID, coin.ID, true, enc)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Exported) != 1 || rep.Exported[0].Files[0].Action != "replaced" || rep.Exported[0].Files[0].File != "door.opus" {
		t.Fatalf("replace: %+v %+v", rep, rep.Exported)
	}
	m := readJSON(t, filepath.Join(dir, "manifest.json"))
	clips := m["clips"].([]any)
	if len(clips) != 1 || clips[0].(map[string]any)["id"] != coin.ID || clips[0].(map[string]any)["file"] != "door.opus" {
		t.Fatalf("manifest: %v", m)
	}
	door, _ = l.Get(door.ID)
	coin, _ = l.Get(coin.ID)
	if door.Status() != "replaced" || len(door.Meta.UsedIn) != 0 || coin.Status() != "keep" || len(coin.Meta.UsedIn) != 1 || coin.Meta.Group != door.Meta.Group {
		t.Fatalf("after replace: door %+v coin %+v", door.Meta, coin.Meta)
	}
}
