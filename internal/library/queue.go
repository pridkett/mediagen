package library

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/audio"
	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// TakeJob is one take being made for a plan.
type TakeJob struct {
	Job     int     `json:"job"`
	Game    string  `json:"game"`
	Kind    string  `json:"kind"`
	ID      string  `json:"id"`
	Take    int     `json:"take"`
	Status  string  `json:"status"` // queued, running, done, failed, cancelled
	Seconds int     `json:"seconds"`
	Error   string  `json:"error,omitempty"`
	Hint    string  `json:"hint,omitempty"`
	Note    string  `json:"note,omitempty"`
	Audio   float64 `json:"-"`

	plan              *Plan
	tool              *tool.Tool
	request           map[string]any
	started, finished time.Time
}

func (j *TakeJob) active() bool { return j.Status == "queued" || j.Status == "running" }

// Queue makes takes for plans, a few at a time.
type Queue struct {
	// Finished, when set, is called after each take that ran.
	Finished func(TakeJob)

	env   *tool.Env
	root  string
	slots chan struct{}
	waits []time.Duration // before each try after a rate limit

	mu   sync.Mutex
	jobs []*TakeJob
	wg   sync.WaitGroup
}

// NewQueue makes a queue that runs that many requests at once.
func NewQueue(env *tool.Env, workers int) *Queue {
	return &Queue{env: env, root: env.Config.LibraryRoot, slots: make(chan struct{}, max(1, workers)),
		waits: []time.Duration{5 * time.Second, 20 * time.Second, 60 * time.Second}}
}

// Add queues one take. A nil request means the entry's own.
func (q *Queue) Add(ctx context.Context, p *Plan, kind, id string, request map[string]any) (TakeJob, error) {
	g, e, err := p.Find(kind, id)
	if err != nil {
		return TakeJob{}, err
	}
	if request == nil {
		request = g.Request(e)
	}
	request = maps.Clone(request)
	for _, k := range []string{"output_name", "output_subdir", "library"} {
		delete(request, k)
	}
	if _, ok := request["n"]; ok {
		request["n"] = 1
	}
	t, _ := tool.Get(g.Tool)
	if _, err := t.Prepare(mustJSON(request)); err != nil {
		return TakeJob{}, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	take := nextTake(p.Dir(q.root, g.Kind, id))
	for _, j := range q.jobs {
		if j.Game == p.Game && j.Kind == g.Kind && j.ID == id && j.Status != "failed" && j.Status != "cancelled" {
			take = max(take, j.Take+1)
		}
	}
	j := &TakeJob{Job: len(q.jobs) + 1, Game: p.Game, Kind: g.Kind, ID: id, Take: take, Status: "queued",
		Audio: RequestSeconds(request), plan: p, tool: t, request: request}
	q.jobs = append(q.jobs, j)
	q.wg.Add(1)
	go q.run(ctx, j)
	return *j, nil
}

// Pending counts an entry's takes that are queued or running.
func (q *Queue) Pending(game string) func(kind, id string) int {
	return func(kind, id string) int {
		q.mu.Lock()
		defer q.mu.Unlock()
		n := 0
		for _, j := range q.jobs {
			if j.active() && j.Game == game && j.Kind == kind && j.ID == id {
				n++
			}
		}
		return n
	}
}

// Jobs lists a game's jobs, oldest first.
func (q *Queue) Jobs(game string) []TakeJob {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := []TakeJob{}
	for _, j := range q.jobs {
		if j.Game != game {
			continue
		}
		c := *j
		if !j.started.IsZero() {
			end := j.finished
			if end.IsZero() {
				end = time.Now()
			}
			c.Seconds = int(end.Sub(j.started).Seconds())
		}
		out = append(out, c)
	}
	return out
}

// Cancel drops what has not started, for one game or (with "") all of them.
// Takes being made finish, since they are already paid for.
func (q *Queue) Cancel(game, why string) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	n := 0
	for _, j := range q.jobs {
		if j.Status == "queued" && (game == "" || j.Game == game) {
			j.Status, j.Error = "cancelled", why
			n++
		}
	}
	return n
}

// Wait blocks until every job has ended.
func (q *Queue) Wait() { q.wg.Wait() }

func (q *Queue) run(ctx context.Context, j *TakeJob) {
	defer q.wg.Done()
	select {
	case q.slots <- struct{}{}:
	case <-ctx.Done():
		q.mu.Lock()
		if j.Status == "queued" {
			j.Status, j.Error = "cancelled", "stopped"
		}
		q.mu.Unlock()
		return
	}
	defer func() { <-q.slots }()
	q.mu.Lock()
	if j.Status != "queued" {
		q.mu.Unlock()
		return
	}
	j.Status, j.started = "running", time.Now()
	q.mu.Unlock()

	err := q.make(ctx, j)

	q.mu.Lock()
	j.finished, j.Hint = time.Now(), ""
	stop := false
	if err != nil {
		e := errs.As(err)
		j.Status, j.Error, j.Hint = "failed", e.Message, strings.Join(e.Hints[:min(2, len(e.Hints))], "; ")
		_, stop = judge(e)
	} else {
		j.Status = "done"
	}
	done := *j
	done.Seconds = int(j.finished.Sub(j.started).Seconds())
	q.mu.Unlock()
	if stop {
		q.Cancel("", "stopped after a failure that would fail every take")
	}
	if q.Finished != nil {
		q.Finished(done)
	}
}

func (q *Queue) make(ctx context.Context, j *TakeJob) error {
	cfg := *q.env.Config
	cfg.OutputDir = j.plan.Dir(q.root, j.Kind, j.ID)
	env := &tool.Env{Config: &cfg, Upstream: q.env.Upstream}
	args := maps.Clone(j.request)
	args["output_name"] = "take-" + jsonText(j.Take)
	args["library"] = map[string]any{"group": j.plan.Group(j.Kind, j.ID)}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	for try := 0; ; try++ {
		var res *tool.Result
		res, err = j.tool.Call(ctx, env, raw)
		if err == nil {
			q.findLoop(ctx, j, res)
		}
		if err == nil || try == len(q.waits) {
			return err
		}
		if again, _ := judge(errs.As(err)); !again {
			return err
		}
		q.mu.Lock()
		j.Hint = "rate limited, trying again in " + q.waits[try].String()
		q.mu.Unlock()
		select {
		case <-time.After(q.waits[try]):
		case <-ctx.Done():
			return err
		}
		q.mu.Lock()
		j.Hint = ""
		q.mu.Unlock()
	}
}

// findLoop gives a new take its loop points. The take is good without them,
// so a failure is only mentioned.
func (q *Queue) findLoop(ctx context.Context, j *TakeJob, res *tool.Result) {
	if g, _, err := j.plan.Find(j.Kind, j.ID); err != nil || !g.Start || len(res.Files) == 0 {
		return
	}
	l, _, err := Open(q.root)
	if err == nil {
		_, _, err = l.SetLoop(ctx, q.env.Config, res.Files[0].Path, -1)
	}
	if err != nil && !errors.Is(err, audio.ErrNoLoop) {
		q.mu.Lock()
		j.Note = "no loop points: " + errs.As(err).Message
		q.mu.Unlock()
	}
}

// judge says whether a failed request is worth repeating, and whether every
// other one would fail the same way. Only refusals are repeated: after a
// timeout the take may have been made and paid for.
func judge(e *errs.Error) (again, stop bool) {
	status, budget := 0, false
	for _, f := range e.Fields {
		if f.Name == "status" {
			status, _ = f.Value.(int)
		}
	}
	for _, s := range append([]string{e.Message}, e.Hints...) {
		budget = budget || strings.Contains(strings.ToLower(s), "budget")
	}
	stop = e.Kind == errs.Config || e.Kind == errs.Auth || status == 402 || budget
	return (status == 429 || status == 503) && !stop, stop
}
