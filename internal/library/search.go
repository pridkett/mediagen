package library

import (
	"path/filepath"
	"sort"
	"strings"
)

// Query selects items. Zero values mean "any".
type Query struct {
	Text       string   `json:"query,omitempty"`
	Kind       string   `json:"kind,omitempty"`
	Tags       []string `json:"tags,omitempty"`
	Status     string   `json:"status,omitempty"` // "" hides reject and replaced; "any" shows all
	Game       string   `json:"game,omitempty"`
	Unused     bool     `json:"unused,omitempty"`
	Tool       string   `json:"tool,omitempty"`
	Model      string   `json:"model,omitempty"`
	Group      string   `json:"group,omitempty"`
	MinSeconds float64  `json:"min_seconds,omitempty"`
	MaxSeconds float64  `json:"max_seconds,omitempty"`
	MinRating  int      `json:"min_rating,omitempty"`
	Sort       string   `json:"sort,omitempty"` // newest (default), oldest, rating, name, longest, shortest
	Limit      int      `json:"limit,omitempty"`
	Offset     int      `json:"offset,omitempty"`
}

// Sorts are the accepted Query.Sort values.
var Sorts = []string{"newest", "oldest", "rating", "name", "longest", "shortest"}

// Search returns the matching items (one page) and the total matched.
func (l *Library) Search(q Query) ([]*Item, int) {
	words := strings.Fields(strings.ToLower(q.Text))
	var out []*Item
	for _, it := range l.Items() {
		if match(it, q, words) {
			out = append(out, it)
		}
	}
	switch q.Sort {
	case "oldest":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Created < out[j].Created })
	case "rating":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Meta.Rating > out[j].Meta.Rating })
	case "name":
		sort.SliceStable(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	case "longest":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Seconds > out[j].Seconds })
	case "shortest":
		sort.SliceStable(out, func(i, j int) bool { return out[i].Seconds < out[j].Seconds })
	}
	total := len(out)
	if q.Offset > 0 {
		if q.Offset >= len(out) {
			out = nil
		} else {
			out = out[q.Offset:]
		}
	}
	if q.Limit > 0 && len(out) > q.Limit {
		out = out[:q.Limit]
	}
	return out, total
}

func match(it *Item, q Query, words []string) bool {
	if q.Kind != "" && it.Kind != q.Kind {
		return false
	}
	switch q.Status {
	case "":
		if s := it.Status(); s == "reject" || s == "replaced" {
			return false
		}
	case "any":
	default:
		if it.Status() != q.Status {
			return false
		}
	}
	if q.Tool != "" && it.Tool != q.Tool {
		return false
	}
	if q.Model != "" && !strings.Contains(strings.ToLower(it.Model), strings.ToLower(q.Model)) {
		return false
	}
	if q.Group != "" && it.Meta.Group != q.Group {
		return false
	}
	if q.MinRating > 0 && it.Meta.Rating < q.MinRating {
		return false
	}
	if q.MinSeconds > 0 && it.Seconds < q.MinSeconds {
		return false
	}
	if q.MaxSeconds > 0 && (it.Seconds == 0 || it.Seconds > q.MaxSeconds) {
		return false
	}
	if q.Unused && len(it.Meta.UsedIn) > 0 {
		return false
	}
	if q.Game != "" {
		found := false
		for _, g := range it.Games() {
			if strings.EqualFold(g, q.Game) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	for _, t := range q.Tags {
		if !hasTag(it.Meta.Tags, t) {
			return false
		}
	}
	if len(words) == 0 {
		return true
	}
	hay := strings.ToLower(strings.Join([]string{
		it.Prompt, it.Meta.Title, it.Meta.Notes, strings.Join(it.Meta.Tags, " "),
		filepath.ToSlash(it.RelPath), it.Kind, it.Tool, it.Meta.Source,
	}, "\n"))
	for _, w := range words {
		if !strings.Contains(hay, w) {
			return false
		}
	}
	return true
}

func hasTag(tags []string, t string) bool {
	for _, x := range tags {
		if strings.EqualFold(x, t) {
			return true
		}
	}
	return false
}

// Tags counts every tag in use, for browsing.
func (l *Library) Tags() map[string]int {
	out := map[string]int{}
	for _, it := range l.items {
		for _, t := range it.Meta.Tags {
			out[t]++
		}
	}
	return out
}
