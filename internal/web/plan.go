package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/library"
)

type planSummary struct {
	*library.PlanState
	Entries, Kept, ToReview, Missing int
}

type plansData struct {
	Plans []planSummary
	Bad   string
}

func (s *Server) plans(w http.ResponseWriter, r *http.Request) {
	plans, bad := library.Plans(s.env.Config)
	d := plansData{}
	if bad != nil {
		d.Bad = bad.Error()
	}
	for _, p := range plans {
		st, err := s.state(p)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		sum := planSummary{PlanState: st}
		for _, g := range st.Groups {
			for _, e := range g.Entries {
				sum.Entries++
				sum.ToReview += e.Count("candidate")
				if e.Count("keep") > 0 {
					sum.Kept++
				} else if e.Count("candidate") == 0 {
					sum.Missing++
				}
			}
		}
		d.Plans = append(d.Plans, sum)
	}
	s.render(w, r, "plans", "Plans", d)
}

func (s *Server) state(p *library.Plan) (*library.PlanState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l, err := s.library()
	if err != nil {
		return nil, err
	}
	return p.State(l), nil
}

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	p, err := library.FindPlan(s.env.Config, r.PathValue("game"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, "plan", p.Title, p)
}

// planPlaying serves a file the game plays now. Only files the plan names
// can be asked for.
func (s *Server) planPlaying(w http.ResponseWriter, r *http.Request) {
	p, err := library.FindPlan(s.env.Config, r.PathValue("game"))
	file := r.URL.Query().Get("file")
	if err == nil {
		for _, g := range p.Groups {
			for _, e := range g.Entries {
				if slices.Contains(p.Playing(g, e.ID), file) && library.MediaType(file) != "" {
					w.Header().Set("Content-Type", library.MediaType(file))
					w.Header().Set("Cache-Control", "no-store") // the same name gets new contents
					http.ServeFile(w, r, filepath.Join(filepath.Dir(p.Path), filepath.FromSlash(file)))
					return
				}
			}
		}
	}
	http.NotFound(w, r)
}

func (s *Server) planState(w http.ResponseWriter, r *http.Request) {
	p, err := library.FindPlan(s.env.Config, r.PathValue("game"))
	var st *library.PlanState
	if err == nil {
		s.forget() // a review or a new take may be newer than the last scan
		st, err = s.state(p)
	}
	if err != nil {
		e := errs.As(err)
		writeJSON(w, httpStatus(e), e.JSON())
		return
	}
	writeJSON(w, 200, st)
}

func (s *Server) planJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{"jobs": s.queue.Jobs(r.PathValue("game"))})
}

type planRequest struct {
	Kind    string         `json:"kind"`
	ID      string         `json:"id"`
	Takes   int            `json:"takes"`
	Request map[string]any `json:"request"`
}

// planAct queues and cancels takes, and saves an entry's request. Reviews go
// through library_update, which runs the game's import step.
func (s *Server) planAct(w http.ResponseWriter, r *http.Request) {
	say, err := s.doPlan(w, r)
	if err != nil {
		e := errs.As(err)
		writeJSON(w, httpStatus(e), e.JSON())
		return
	}
	writeJSON(w, 200, map[string]any{"summary": say})
}

func (s *Server) doPlan(w http.ResponseWriter, r *http.Request) (string, error) {
	p, err := library.FindPlan(s.env.Config, r.PathValue("game"))
	if err != nil {
		return "", err
	}
	var in planRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
		return "", errs.Wrap(errs.Usage, err, "the body is not a JSON object")
	}
	switch r.PathValue("action") {
	case "fill":
		s.filling.Lock() // two presses must not both count the same gaps
		defer s.filling.Unlock()
		s.mu.Lock()
		s.scanned = time.Time{}
		l, err := s.library()
		var todo []library.Missing
		if err == nil {
			todo, err = p.Missing(l, in.Kind, nil, in.Takes, s.queue.Pending(p.Game))
		}
		s.mu.Unlock()
		if err != nil {
			return "", err
		}
		n := 0
		for _, m := range todo {
			for range m.N {
				if _, err := s.queue.Add(s.ctx, p, m.Group.Kind, m.Entry.ID, nil); err != nil {
					return "", errs.As(err).With("entry", m.Entry.ID).With("queued_before_it", n)
				}
				n++
			}
		}
		return fmt.Sprintf("%d take(s) queued", n), nil
	case "generate":
		if len(in.Request) == 0 {
			in.Request = nil
		}
		j, err := s.queue.Add(s.ctx, p, in.Kind, in.ID, in.Request)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("%s take %d queued", j.ID, j.Take), nil
	case "cancel":
		return fmt.Sprintf("%d take(s) cancelled", s.queue.Cancel(p.Game, "cancelled")), nil
	case "request":
		if err := p.SaveRequest(in.Kind, in.ID, in.Request); err != nil {
			return "", err
		}
		return fmt.Sprintf("%s: saved in %s", in.ID, filepath.Base(p.Path)), nil
	}
	return "", errs.New(errs.Usage, "unknown action %q", r.PathValue("action"))
}
