package tool

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"

	"github.com/pridkett/mediagen/internal/errs"
)

// Problem is one thing wrong with the arguments.
type Problem struct {
	Path    string `json:"path"`                // dotted field path, "" for the root
	Message string `json:"message"`             // what is wrong
	Doc     string `json:"field_doc,omitempty"` // what the field accepts
}

// check walks the common JSON Schema keywords and reports every problem it
// finds, in plain words. The full validator runs afterwards as a backstop.
func check(s map[string]any, v any, path string) []Problem {
	var out []Problem
	add := func(format string, a ...any) {
		out = append(out, Problem{Path: path, Message: fmt.Sprintf(format, a...), Doc: Constraints(s)})
	}
	if t, ok := s["type"].(string); ok && !typeOK(t, v) {
		add("must be %s, got %s %s", article(t), jsonType(v), preview(v))
		return out
	}
	if enum, ok := s["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			if fmt.Sprint(e) == fmt.Sprint(v) {
				found = true
			}
		}
		if !found {
			msg := fmt.Sprintf("%s is not one of the allowed values", preview(v))
			if sug := closest(fmt.Sprint(v), stringsOf(enum)); sug != "" {
				msg += fmt.Sprintf(" (did you mean %q?)", sug)
			}
			add("%s", msg)
		}
	}
	switch x := v.(type) {
	case float64:
		if m, ok := num(s["minimum"]); ok && x < m {
			add("%s is below the minimum %s", fmtNum(x), fmtNum(m))
		}
		if m, ok := num(s["maximum"]); ok && x > m {
			add("%s is above the maximum %s", fmtNum(x), fmtNum(m))
		}
	case string:
		if m, ok := num(s["minLength"]); ok && float64(len([]rune(x))) < m {
			add("is %d characters; needs at least %s", len([]rune(x)), fmtNum(m))
		}
		if m, ok := num(s["maxLength"]); ok && float64(len([]rune(x))) > m {
			add("is %d characters; at most %s allowed", len([]rune(x)), fmtNum(m))
		}
		if p, ok := s["pattern"].(string); ok {
			if re, err := regexp.Compile(p); err == nil && !re.MatchString(x) {
				add("%s does not match the required pattern %s", preview(x), p)
			}
		}
	case []any:
		if m, ok := num(s["minItems"]); ok && float64(len(x)) < m {
			add("has %d items; needs at least %s", len(x), fmtNum(m))
		}
		if m, ok := num(s["maxItems"]); ok && float64(len(x)) > m {
			add("has %d items; at most %s allowed", len(x), fmtNum(m))
		}
		if items, ok := s["items"].(map[string]any); ok {
			for i, item := range x {
				out = append(out, check(items, item, fmt.Sprintf("%s[%d]", path, i))...)
			}
		}
	case map[string]any:
		props, _ := s["properties"].(map[string]any)
		if req, ok := s["required"].([]any); ok {
			for _, r := range req {
				name := r.(string)
				if _, ok := x[name]; !ok {
					sub, _ := props[name].(map[string]any)
					out = append(out, Problem{Path: join(path, name), Message: "is required but missing", Doc: Constraints(sub)})
				}
			}
		}
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sub, known := props[k].(map[string]any)
			if !known {
				if s["additionalProperties"] == false {
					names := make([]string, 0, len(props))
					for n := range props {
						names = append(names, n)
					}
					sort.Strings(names)
					msg := "is not a field of this tool"
					if sug := closest(k, names); sug != "" {
						msg += fmt.Sprintf(" (did you mean %q?)", sug)
					}
					out = append(out, Problem{Path: join(path, k), Message: msg, Doc: "known fields: " + strings.Join(names, ", ")})
				}
				continue
			}
			out = append(out, check(sub, x[k], join(path, k))...)
		}
	}
	return out
}

func validationError(t *Tool, probs []Problem, args Args) *errs.Error {
	word := "problem"
	if len(probs) > 1 {
		word = "problems"
	}
	e := errs.New(errs.Validation, "%d %s with the arguments for %s", len(probs), word, t.Name)
	for _, p := range probs {
		name := p.Path
		if name == "" {
			name = "(arguments)"
		}
		val := p.Message
		if p.Doc != "" {
			val += "\n→ accepts: " + p.Doc
		}
		e.With(name, val)
	}
	e.Hint("`mediagen help %s` documents every field; `mediagen schema %s` prints the JSON Schema", t.Name, t.Name)
	if len(t.Examples) > 0 {
		e.Hint("a working example: %s", t.Examples[0].Args)
	}
	return e
}

// Constraints summarises what a schema accepts in one line:
// `integer, 1-10, default 1` or `one of: png, webp, jpeg`.
func Constraints(s map[string]any) string {
	if s == nil {
		return ""
	}
	var parts []string
	t, _ := s["type"].(string)
	if t == "array" {
		if items, ok := s["items"].(map[string]any); ok {
			if it, ok := items["type"].(string); ok {
				t = "array of " + it
			}
		}
	}
	if t != "" {
		parts = append(parts, t)
	}
	if enum, ok := s["enum"].([]any); ok {
		parts = append(parts, "one of: "+strings.Join(stringsOf(enum), ", "))
	}
	lo, hasLo := num(s["minimum"])
	hi, hasHi := num(s["maximum"])
	switch {
	case hasLo && hasHi:
		parts = append(parts, fmtNum(lo)+" to "+fmtNum(hi))
	case hasLo:
		parts = append(parts, "≥ "+fmtNum(lo))
	case hasHi:
		parts = append(parts, "≤ "+fmtNum(hi))
	}
	if m, ok := num(s["maxLength"]); ok {
		parts = append(parts, "max "+fmtNum(m)+" chars")
	}
	if m, ok := num(s["maxItems"]); ok {
		lo := "0"
		if n, ok := num(s["minItems"]); ok {
			lo = fmtNum(n)
		}
		parts = append(parts, lo+"-"+fmtNum(m)+" items")
	}
	if p, ok := s["pattern"].(string); ok && s["enum"] == nil {
		parts = append(parts, "pattern "+p)
	}
	if d, ok := s["default"]; ok {
		parts = append(parts, "default "+preview(d))
	}
	return strings.Join(parts, ", ")
}

func typeOK(t string, v any) bool {
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == math.Trunc(f)
	case "number":
		_, ok := v.(float64)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	}
	return true
}

func jsonType(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case float64:
		if x == math.Trunc(x) {
			return "an integer"
		}
		return "a number"
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return fmt.Sprintf("%T", v)
}

func article(t string) string {
	switch t {
	case "integer", "object", "array":
		return "an " + t
	}
	return "a " + t
}

func preview(v any) string {
	switch x := v.(type) {
	case string:
		if len(x) > 40 {
			x = x[:40] + "…"
		}
		return fmt.Sprintf("%q", x)
	case float64:
		return fmtNum(x)
	case map[string]any:
		return "{…}"
	case []any:
		return fmt.Sprintf("[%d items]", len(x))
	}
	return fmt.Sprint(v)
}

func num(v any) (float64, bool) {
	f, ok := v.(float64)
	return f, ok
}

func fmtNum(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		return fmt.Sprintf("%d", int64(f))
	}
	return fmt.Sprintf("%g", f)
}

func stringsOf(a []any) []string {
	out := make([]string, len(a))
	for i, v := range a {
		out[i] = fmt.Sprint(v)
	}
	return out
}

func join(path, k string) string {
	if path == "" {
		return k
	}
	return path + "." + k
}

// closest returns the candidate nearest to s by edit distance, if close.
func closest(s string, cands []string) string {
	best, bestD := "", 1<<30
	for _, c := range cands {
		if d := lev(strings.ToLower(s), strings.ToLower(c)); d < bestD {
			best, bestD = c, d
		}
	}
	if bestD <= max(2, len(s)/3) {
		return best
	}
	return ""
}

// Closest is closest, exported for the CLI's "unknown command" suggestions.
func Closest(s string, cands []string) string { return closest(s, cands) }

func lev(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur := make([]int, len(rb)+1)
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}
