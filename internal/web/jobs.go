package web

import (
	"context"
	"crypto/rand"
	"sync"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Job is a slow call (generation) run in the background so the page can
// show progress instead of hanging.
type Job struct {
	ID       string         `json:"id"`
	Title    string         `json:"title"`
	State    string         `json:"state"` // running, done, failed
	Started  time.Time      `json:"started"`
	Finished *time.Time     `json:"finished,omitempty"`
	Result   any            `json:"result,omitempty"`
	Error    map[string]any `json:"error,omitempty"`
	ErrText  string         `json:"-"`
}

type jobs struct {
	mu   sync.Mutex
	byID map[string]*Job
}

func newJobs() *jobs { return &jobs{byID: map[string]*Job{}} }

func (j *jobs) start(title string, run func(context.Context) (any, error)) string {
	id := rand.Text()[:10]
	job := &Job{ID: id, Title: title, State: "running", Started: time.Now()}
	j.mu.Lock()
	j.byID[id] = job
	// keep the last 100
	if len(j.byID) > 100 {
		var oldest *Job
		for _, x := range j.byID {
			if oldest == nil || x.Started.Before(oldest.Started) {
				oldest = x
			}
		}
		delete(j.byID, oldest.ID)
	}
	j.mu.Unlock()
	go func() {
		res, err := run(context.Background())
		now := time.Now()
		j.mu.Lock()
		defer j.mu.Unlock()
		job.Finished = &now
		if err != nil {
			e := errs.As(err)
			job.State, job.Error, job.ErrText = "failed", e.JSON(), e.Render(errs.Plain)
			return
		}
		job.State, job.Result = "done", res
	}()
	return id
}

// get returns a copy, safe to read while the job runs.
func (j *jobs) get(id string) (Job, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	x, ok := j.byID[id]
	if !ok {
		return Job{}, false
	}
	return *x, true
}
