package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pridkett/mediagen/internal/library"
)

const planJSON = `{
  "title": "Test game",
  "game": "testgame",
  "on_change": ["./install.sh", "{kind}", "{id}"],
  "extra": "a < b & c",
  "groups": [
    {
      "kind": "sfx",
      "title": "Effects",
      "tool": "sound_effect",
      "playing": ["sfx/{id}.mp3"],
      "defaults": {"duration_seconds": 1},
      "entries": [
        {"id": "door", "detail": "A door", "keep": [1, 2], "request": {"text": "door creak"}},
        {"id": "coin", "request": {"text": "coin"}}
      ]
    }
  ]
}
`

// The game's import step: it saves what it was told, and refuses when
// told to by a file.
const installSh = `#!/bin/sh
cat > got-$2.json
if [ -e refuse ]; then echo '{"error": "the sound does not fit", "hint": "shorten it"}'; exit 1; fi
id=$(sed -n 's/.*"id":"\([0-9a-f]\{12\}\)","model".*"status":"keep".*/\1/p' got-$2.json)
echo "{\"summary\": \"$2 updated\", \"used\": {\"$id\": \"sfx/$2.mp3\"}}"
`

func planServer(t *testing.T, provider http.HandlerFunc) (*httptest.Server, string, string) {
	up := httptest.NewServer(provider)
	t.Cleanup(up.Close)
	game := t.TempDir()
	path := filepath.Join(game, "plan.json")
	os.WriteFile(path, []byte(planJSON), 0o644)
	os.WriteFile(filepath.Join(game, "install.sh"), []byte(installSh), 0o755)
	os.MkdirAll(filepath.Join(game, "sfx"), 0o755)
	os.WriteFile(filepath.Join(game, "sfx", "door.mp3"), []byte("ID3 old door"), 0o644)
	srv, root := setup(t, map[string]string{"MEDIAGEN_PLANS": path, "MEDIAGEN_MODE": "direct",
		"MEDIAGEN_ELEVENLABS_BASE_URL": up.URL, "MEDIAGEN_ELEVENLABS_API_KEY": "k"})
	return srv, root, game
}

func planState(t *testing.T, url string) library.PlanState {
	t.Helper()
	code, body := get(t, http.DefaultClient, url+"/api/plan/testgame", nil)
	var st library.PlanState
	if code != 200 || json.Unmarshal([]byte(body), &st) != nil {
		t.Fatalf("state: %d %s", code, body)
	}
	return st
}

func waitIdle(t *testing.T, url string) []library.TakeJob {
	t.Helper()
	for range 200 {
		_, body := get(t, http.DefaultClient, url+"/api/plan/testgame/jobs", nil)
		var out struct{ Jobs []library.TakeJob }
		json.Unmarshal([]byte(body), &out)
		busy := false
		for _, j := range out.Jobs {
			busy = busy || j.Status == "queued" || j.Status == "running"
		}
		if !busy {
			return out.Jobs
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("the queue never finished")
	return nil
}

func TestPlanFillAndReview(t *testing.T) {
	var calls atomic.Int32
	srv, root, game := planServer(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		w.Write([]byte("ID3 take " + strconv.Itoa(int(calls.Add(1)))))
	})
	for _, p := range []string{"/plans", "/plan/testgame", "/static/plan.js", "/plan/testgame/playing?file=sfx/door.mp3"} {
		if code, body := get(t, http.DefaultClient, srv.URL+p, nil); code != 200 {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
	for _, f := range []string{"plan.json", "install.sh", "../x.mp3", "sfx/coin.mp3"} {
		if code, _ := get(t, http.DefaultClient, srv.URL+"/plan/testgame/playing?file="+f, nil); code != 404 {
			t.Errorf("playing %s: %d", f, code)
		}
	}
	fill := func(want string) {
		t.Helper()
		if code, body := post(t, srv.URL+"/api/plan/testgame/fill", `{"kind":"sfx","takes":2}`, nil); code != 200 || !strings.Contains(body, want) {
			t.Fatalf("fill: %d %s", code, body)
		}
	}
	fill("4 take(s) queued")
	fill("0 take(s) queued") // those under way count
	waitIdle(t, srv.URL)
	door := planState(t, srv.URL).Groups[0].Entries[0]
	if len(door.Takes) != 2 || door.Takes[0].Number != 1 || door.Takes[1].Number != 2 || door.Playing[0] != "sfx/door.mp3" {
		t.Fatalf("door: %+v", door)
	}
	if _, err := os.Stat(filepath.Join(root, "testgame", "sfx", "door", "take-1.mp3")); err != nil {
		t.Error(err)
	}

	update := func(body string) (int, string) {
		return post(t, srv.URL+"/api/call/library_update", body, nil)
	}
	id := door.Takes[1].ID
	if code, body := update(`{"id":"` + id + `","status":"keep","rating":4}`); code != 200 || !strings.Contains(body, "door updated") {
		t.Fatalf("keep: %d %s", code, body)
	}
	b, _ := os.ReadFile(filepath.Join(game, "got-door.json"))
	var got struct {
		Game, Kind, ID string
		Entry          map[string]any
		Takes          []struct {
			ID, Path, Status string
			Rating           int
		}
	}
	if json.Unmarshal(b, &got) != nil || got.Entry["keep"] == nil || len(got.Takes) != 2 || got.Takes[1].Status != "keep" || got.Takes[1].Rating != 4 {
		t.Fatalf("the import step got %s", b)
	}
	if f := planState(t, srv.URL).Groups[0].Entries[0].Takes[1].File; f != "sfx/door.mp3" {
		t.Errorf("used file: %q", f)
	}

	// A refusal undoes the review.
	os.WriteFile(filepath.Join(game, "refuse"), nil, 0o644)
	if code, body := update(`{"id":"` + id + `","status":"reject"}`); code == 200 || !strings.Contains(body, "does not fit") || !strings.Contains(body, "shorten it") {
		t.Errorf("refused: %d %s", code, body)
	}
	if st := planState(t, srv.URL).Groups[0].Entries[0].Takes[1].Status; st != "keep" {
		t.Errorf("after a refusal the take is %s", st)
	}
	// Notes don't concern the game.
	if code, body := update(`{"id":"` + id + `","notes":"nice"}`); code != 200 {
		t.Errorf("notes: %d %s", code, body)
	}
	os.Remove(filepath.Join(game, "refuse"))

	// Only rejected takes leave a gap, and numbers are not reused.
	update(`{"id":"` + door.Takes[0].ID + `","status":"reject"}`)
	fill("1 take(s) queued")
	waitIdle(t, srv.URL)
	if takes := planState(t, srv.URL).Groups[0].Entries[0].Takes; len(takes) != 3 || takes[2].Number != 3 {
		t.Errorf("after refilling: %+v", takes)
	}
}

func TestPlanSaveRequest(t *testing.T) {
	srv, _, game := planServer(t, func(w http.ResponseWriter, r *http.Request) {})
	url := srv.URL + "/api/plan/testgame/request"
	if code, body := post(t, url, `{"kind":"sfx","id":"door","request":{"text":"iron <door> & chain","duration_seconds":1,"loop":true}}`, nil); code != 200 {
		t.Fatalf("save: %d %s", code, body)
	}
	b, _ := os.ReadFile(filepath.Join(game, "plan.json"))
	var plan, was map[string]any
	json.Unmarshal([]byte(planJSON), &was)
	if err := json.Unmarshal(b, &plan); err != nil {
		t.Fatal(err)
	}
	entry := func(m map[string]any) map[string]any {
		return m["groups"].([]any)[0].(map[string]any)["entries"].([]any)[0].(map[string]any)
	}
	req := entry(plan)["request"].(map[string]any)
	if len(req) != 2 || req["text"] != "iron <door> & chain" || req["loop"] != true {
		t.Errorf("request: %v", req)
	}
	entry(plan)["request"] = entry(was)["request"]
	x, _ := json.Marshal(plan)
	y, _ := json.Marshal(was)
	if string(x) != string(y) || !strings.Contains(string(b), "a < b & c") || !strings.HasPrefix(string(b), "{\n  \"title\"") {
		t.Errorf("the rest changed: %s", b)
	}
	if code, _ := post(t, url, `{"kind":"sfx","id":"door","request":{"text":"x","duration_seconds":900}}`, nil); code != 400 {
		t.Errorf("a request the tool refuses was saved: %d", code)
	}
}

func TestPlanStopsWhenEveryTakeWouldFail(t *testing.T) {
	var calls atomic.Int32
	srv, _, _ := planServer(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusPaymentRequired)
		w.Write([]byte(`{"detail":{"message":"payment required"}}`))
	})
	post(t, srv.URL+"/api/plan/testgame/fill", `{"kind":"sfx","takes":5}`, nil)
	failed, cancelled := 0, 0
	for _, j := range waitIdle(t, srv.URL) {
		switch j.Status {
		case "failed":
			failed++
		case "cancelled":
			cancelled++
		}
	}
	if failed+cancelled != 10 || cancelled < 6 || int(calls.Load()) != failed {
		t.Errorf("%d failed, %d cancelled, %d requests", failed, cancelled, calls.Load())
	}
}
