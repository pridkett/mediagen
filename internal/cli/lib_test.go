package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLibCommands(t *testing.T) {
	cleanEnv(t)
	root := t.TempDir()
	t.Setenv("MEDIAGEN_LIBRARY_ROOT", root)
	img := filepath.Join(t.TempDir(), "keeper.gif")
	// a 1x1 GIF
	gif := []byte("GIF89a\x01\x00\x01\x00\x80\x00\x00\x00\x00\x00\xff\xff\xff!\xf9\x04\x01\x00\x00\x00\x00,\x00\x00\x00\x00\x01\x00\x01\x00\x00\x02\x02D\x01\x00;")
	if err := os.WriteFile(img, gif, 0o644); err != nil {
		t.Fatal(err)
	}

	out, errOut, code := run(t, "lib", "add", img, "--prompt", "lighthouse keeper", "--tag", "character", "--source", "chatgpt", "--json")
	if code != 0 {
		t.Fatalf("add: %d %s %s", code, out, errOut)
	}
	var added struct {
		Copied bool           `json:"copied"`
		Item   map[string]any `json:"item"`
	}
	if err := json.Unmarshal([]byte(out), &added); err != nil || !added.Copied {
		t.Fatalf("add output: %v %s", err, out)
	}
	id := added.Item["id"].(string)

	if out, _, code = run(t, "lib", "tag", id[:5], "+portrait", "-character"); code != 0 || !strings.Contains(out, "portrait") || strings.Contains(out, "character") {
		t.Fatalf("tag: %d %s", code, out)
	}
	if out, _, code = run(t, "lib", "set", id, "status=keep", "rating=5", "title=Keeper"); code != 0 || !strings.Contains(out, "Keeper") {
		t.Fatalf("set: %d %s", code, out)
	}
	out, _, code = run(t, "lib", "search", "keeper", "--json")
	var res struct {
		Total int `json:"total"`
		Items []struct {
			ID     string   `json:"id"`
			Status string   `json:"status"`
			Tags   []string `json:"tags"`
		} `json:"items"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &res) != nil || res.Total != 1 || res.Items[0].Status != "keep" {
		t.Fatalf("search: %d %s", code, out)
	}
	if _, _, code = run(t, "lib", "set", id, "rating=9"); code != 3 {
		t.Fatalf("bad rating exit = %d", code)
	}
	if _, _, code = run(t, "lib", "set", id, "colour=red"); code != 2 {
		t.Fatalf("unknown key exit = %d", code)
	}
	if out, _, code = run(t, "lib", "show", "nope", "--json"); code != 3 || !strings.Contains(out, `"error"`) {
		t.Fatalf("show unknown: %d %s", code, out)
	}
	if out, _, code = run(t, "lib", "scan"); code != 0 || !strings.Contains(out, "1 items") {
		t.Fatalf("scan: %d %s", code, out)
	}
	// the MCP tool name works as a command too
	if out, _, code = run(t, "library_get", `{"id":"`+id+`","preview":false}`, "--json"); code != 0 || !strings.Contains(out, "lighthouse keeper") {
		t.Fatalf("library_get: %d %s", code, out)
	}
}
