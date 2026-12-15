package library

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/pridkett/mediagen/internal/config"
	_ "github.com/pridkett/mediagen/internal/providers/elevenlabs" // music_compose
)

func f64(v float64) *float64 { return &v }

func TestLoopPoints(t *testing.T) {
	l, _, _ := Open(fixture(t))
	it, err := l.Update("door.wav", Patch{Start: f64(0.2504), End: f64(1.25), LoopMatch: f64(0.7)})
	if err != nil || it.Meta.Start != 0.25 || it.Meta.End != 1.25 || it.Meta.LoopMatch != 0.7 {
		t.Fatalf("%v %+v", err, it.Meta)
	}
	if _, err := l.Update("door.wav", Patch{Start: f64(1.3)}); err == nil {
		t.Fatal("a loop that ends before it starts was accepted")
	}
	// moved by hand, it is no longer mediagen's choice
	if it, err = l.Update("door.wav", Patch{End: f64(0)}); err != nil || it.Meta.End != 0 || it.Meta.LoopMatch != 0 {
		t.Fatalf("%v %+v", err, it.Meta)
	}
}

// Setting a loop tells the game where it begins and ends.
func TestSetLoopRunsImport(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not installed")
	}
	root := t.TempDir()
	song := filepath.Join(root, "g/music/hub/take-1.wav")
	os.MkdirAll(filepath.Dir(song), 0o755)
	// changing tones that repeat exactly
	tone := "sin(2*PI*(220+40*mod(floor(mod(t,30)*2)*7,13))*t)*0.3*exp(-3*mod(t,0.5))"
	if out, err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "aevalsrc='"+tone+"':s=16000:d=66", song).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	writeJSON(t, filepath.Join(root, "g/music/hub/take-1.json"), map[string]any{
		"tool": "music_compose", "file": "take-1.wav", "library": map[string]any{"kind": "music", "group": "g/music/hub"}})
	game := t.TempDir()
	os.WriteFile(filepath.Join(game, "in.sh"), []byte("#!/bin/sh\ncat > got.json\necho '{\"summary\":\"ok\"}'\n"), 0o755)
	plan := filepath.Join(game, "plan.json")
	os.WriteFile(plan, []byte(`{"game":"g","on_change":["./in.sh"],"groups":[{"kind":"music","tool":"music_compose","start":true,"entries":[{"id":"hub"}]}]}`), 0o644)
	l, _, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	it, notes, err := l.SetLoop(context.Background(), &config.Config{LibraryRoot: root, Plans: []string{plan}}, "take-1.wav", -1)
	if err != nil || len(notes) != 2 {
		t.Fatalf("%v %v", notes, err)
	}
	if it.Meta.End-it.Meta.Start < 20 || it.Meta.LoopMatch < 0.9 {
		t.Fatalf("loop: %+v", it.Meta)
	}
	var got struct {
		Takes []struct{ Start, End float64 }
	}
	b, _ := os.ReadFile(filepath.Join(game, "got.json"))
	if json.Unmarshal(b, &got) != nil || len(got.Takes) != 1 || got.Takes[0].Start != it.Meta.Start || got.Takes[0].End != it.Meta.End {
		t.Fatalf("the game was told %s", b)
	}
}
