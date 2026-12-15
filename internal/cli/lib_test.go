package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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

func TestLibVariantAndReplace(t *testing.T) {
	cleanEnv(t)
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		bodies = append(bodies, b)
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3 take " + strconv.Itoa(len(bodies))))
	}))
	defer srv.Close()
	t.Setenv("ELEVENLABS_API_KEY", "k")
	t.Setenv("MEDIAGEN_ELEVENLABS_BASE_URL", srv.URL)
	root := os.Getenv("MEDIAGEN_OUTPUT_DIR") // the library defaults to the output folder

	out, errOut, code := run(t, "sfx", `{"text":"door creak","library":{"title":"Door","tags":["door"]}}`, "--set", "output_name=door", "--json")
	if code != 0 {
		t.Fatalf("sfx: %d %s %s", code, out, errOut)
	}
	if _, sent := bodies[0]["library"]; sent {
		t.Fatalf("library fields were sent upstream: %v", bodies[0])
	}
	out, _, code = run(t, "lib", "show", "door.mp3", "--json")
	var orig map[string]any
	json.Unmarshal([]byte(out), &orig)
	lib, _ := orig["library"].(map[string]any)
	if code != 0 || lib["title"] != "Door" {
		t.Fatalf("filed: %d %s", code, out)
	}
	id := orig["id"].(string)

	out, errOut, code = run(t, "lib", "variant", id, "--n", "2", "--prompt-add", "further away", "--json")
	if code != 0 {
		t.Fatalf("variant: %d %s %s", code, out, errOut)
	}
	if len(bodies) != 3 || bodies[2]["text"] != "door creak, further away" {
		t.Fatalf("variant requests: %v", bodies)
	}
	var rep struct {
		Group string           `json:"group"`
		Items []map[string]any `json:"items"`
	}
	json.Unmarshal([]byte(out), &rep)
	if len(rep.Items) != 2 || rep.Group != "g-"+id {
		t.Fatalf("variant report: %s", out)
	}
	v := rep.Items[0]["library"].(map[string]any)
	if v["variant_of"] != id || v["role"] != "complement" || v["tags"].([]any)[0] != "door" ||
		filepath.Dir(rep.Items[0]["path"].(string)) != root {
		t.Fatalf("variant item: %v", rep.Items[0])
	}
	newID := rep.Items[1]["id"].(string)
	if out, _, code = run(t, "lib", "replace", id, newID); code != 0 {
		t.Fatalf("replace: %d %s", code, out)
	}
	out, _, _ = run(t, "lib", "search", "--json")
	if strings.Contains(out, id) {
		t.Fatalf("replaced item still listed: %s", out)
	}
	out, _, _ = run(t, "lib", "search", "--group", "g-"+id, "--status", "any", "--json")
	var all struct {
		Total int `json:"total"`
	}
	json.Unmarshal([]byte(out), &all)
	if all.Total != 3 {
		t.Fatalf("group: %s", out)
	}
}
