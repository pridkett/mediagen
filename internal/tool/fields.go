package tool

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/pridkett/mediagen/internal/diag"
)

// Field is one argument, flattened out of the JSON Schema for help and errors.
type Field struct {
	// Name is the path as --set takes it; "[]" marks array items.
	Name        string   `json:"name"`
	Type        string   `json:"type"`
	Required    bool     `json:"required"`
	Description string   `json:"description,omitempty"`
	Default     any      `json:"default,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Min         *float64 `json:"minimum,omitempty"`
	Max         *float64 `json:"maximum,omitempty"`
	Pattern     string   `json:"pattern,omitempty"`
	MinLength   *int     `json:"min_length,omitempty"`
	MaxLength   *int     `json:"max_length,omitempty"`
	MinItems    *int     `json:"min_items,omitempty"`
	MaxItems    *int     `json:"max_items,omitempty"`
	Examples    []any    `json:"examples,omitempty"`
	// Nested counts the levels above this field.
	Nested int `json:"-"`
}

type node struct {
	Type                 string                     `json:"type"`
	Description          string                     `json:"description"`
	Default              any                        `json:"default"`
	Enum                 []any                      `json:"enum"`
	Minimum              *float64                   `json:"minimum"`
	Maximum              *float64                   `json:"maximum"`
	Pattern              string                     `json:"pattern"`
	MinLength            *int                       `json:"minLength"`
	MaxLength            *int                       `json:"maxLength"`
	MinItems             *int                       `json:"minItems"`
	MaxItems             *int                       `json:"maxItems"`
	Examples             []any                      `json:"examples"`
	Required             []string                   `json:"required"`
	Properties           json.RawMessage            `json:"properties"`
	Items                json.RawMessage            `json:"items"`
	AdditionalProperties json.RawMessage            `json:"additionalProperties"`
	props                map[string]json.RawMessage // decoded Properties
}

func parseNode(raw json.RawMessage) node {
	var n node
	_ = json.Unmarshal(raw, &n)
	_ = json.Unmarshal(n.Properties, &n.props)
	return n
}

// orderedKeys returns an object's keys in the order they were written.
func orderedKeys(raw json.RawMessage) []string {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			break
		}
		keys = append(keys, k.(string))
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			break
		}
	}
	return keys
}

// Fields lists every argument: required ones first, then in schema order,
// then the ones mediagen adds (model, output_name, output_subdir). Nested
// fields follow their parent.
func (t *Tool) Fields() []Field {
	full, _ := t.schema()
	raw, _ := json.Marshal(full)
	merged := parseNode(raw)
	keys := orderedKeys(parseNode(t.Schema).Properties)
	for _, k := range []string{"model", "output_name", "output_subdir"} {
		if _, ok := merged.props[k]; ok && !slices.Contains(keys, k) {
			keys = append(keys, k)
		}
	}
	// nested orders come from the original text, where keys are in order
	orig := parseNode(t.Schema)
	for k, v := range orig.props {
		merged.props[k] = v
	}
	return flatten(merged, keys, "", 0)
}

func flatten(n node, keys []string, prefix string, depth int) []Field {
	slices.SortStableFunc(keys, func(a, b string) int {
		ra, rb := slices.Contains(n.Required, a), slices.Contains(n.Required, b)
		switch {
		case ra == rb:
			return 0
		case ra:
			return -1
		}
		return 1
	})
	var out []Field
	for _, k := range keys {
		c := parseNode(n.props[k])
		f := Field{Name: prefix + k, Type: c.Type, Required: slices.Contains(n.Required, k), Description: c.Description,
			Default: c.Default, Enum: c.Enum, Min: c.Minimum, Max: c.Maximum, Pattern: c.Pattern,
			MinLength: c.MinLength, MaxLength: c.MaxLength, MinItems: c.MinItems, MaxItems: c.MaxItems, Examples: c.Examples, Nested: depth}
		child, childPrefix := c, f.Name+"."
		if c.Type == "array" {
			child, childPrefix = parseNode(c.Items), f.Name+"[]."
			f.Type = "array of " + child.Type + "s"
		}
		out = append(out, f)
		out = append(out, flatten(child, orderedKeys(child.Properties), childPrefix, depth+1)...)
	}
	return out
}

// Limits describes the accepted values in words, e.g. "0.5 to 30" or
// "one of: low, high".
func (f Field) Limits() string {
	var parts []string
	if len(f.Enum) > 0 {
		s := make([]string, len(f.Enum))
		for i, v := range f.Enum {
			s[i] = fmt.Sprint(v)
		}
		parts = append(parts, "one of: "+strings.Join(s, ", "))
	}
	switch {
	case f.Min != nil && f.Max != nil:
		parts = append(parts, fmt.Sprintf("%s to %s", num(*f.Min), num(*f.Max)))
	case f.Min != nil:
		parts = append(parts, "at least "+num(*f.Min))
	case f.Max != nil:
		parts = append(parts, "at most "+num(*f.Max))
	}
	if f.MaxLength != nil {
		parts = append(parts, fmt.Sprintf("up to %d characters", *f.MaxLength))
	}
	if f.MaxItems != nil {
		parts = append(parts, fmt.Sprintf("%d to %d items", deref(f.MinItems), *f.MaxItems))
	}
	if f.Pattern != "" {
		parts = append(parts, "matches "+f.Pattern)
	}
	return strings.Join(parts, "; ")
}

func deref(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func num(f float64) string {
	b, _ := json.Marshal(f)
	return string(b)
}

// Problem is one thing wrong with a payload.
type Problem struct {
	Field    string `json:"field"`
	Problem  string `json:"problem"`
	Got      any    `json:"got,omitempty"`
	Accepted string `json:"accepted,omitempty"`
	About    string `json:"about,omitempty"`
}

func (p Problem) String() string {
	s := p.Field + ": " + p.Problem
	if p.Got != nil {
		b, _ := json.Marshal(p.Got)
		s += ", got " + cut(string(b), 80)
	}
	if p.Accepted != "" {
		s += " (accepted: " + p.Accepted + ")"
	}
	return s
}

func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// problems finds everything wrong with args, not just the first thing. The
// schema library has the last word on validity; this only explains.
func (t *Tool) problems(args map[string]any) []Problem {
	full, _ := t.schema()
	raw, _ := json.Marshal(full)
	return checkObject(parseNode(raw), args, "")
}

func checkObject(n node, v map[string]any, prefix string) []Problem {
	var out []Problem
	names := make([]string, 0, len(n.props))
	for k := range n.props {
		names = append(names, k)
	}
	slices.Sort(names)
	for _, k := range n.Required {
		if _, ok := v[k]; !ok {
			c := parseNode(n.props[k])
			out = append(out, Problem{Field: prefix + k, Problem: "required " + c.Type + " is missing", About: c.Description})
		}
	}
	given := make([]string, 0, len(v))
	for k := range v {
		given = append(given, k)
	}
	slices.Sort(given)
	for _, k := range given {
		raw, ok := n.props[k]
		if ok {
			out = append(out, checkValue(parseNode(raw), v[k], prefix+k)...)
			continue
		}
		if string(n.AdditionalProperties) != "false" {
			continue
		}
		p := Problem{Field: prefix + k, Problem: "no such field"}
		if c := diag.Closest(k, names); c != "" {
			p.Problem += `; did you mean "` + c + `"?`
		}
		if _, hasExtra := n.props["extra"]; hasExtra {
			p.About = `To send a field mediagen doesn't know to the API anyway, put it inside "extra".`
		}
		p.Accepted = strings.Join(names, ", ")
		out = append(out, p)
	}
	return out
}

func checkValue(n node, v any, name string) []Problem {
	f := Field{Type: n.Type, Enum: n.Enum, Min: n.Minimum, Max: n.Maximum, Pattern: n.Pattern, MaxLength: n.MaxLength, MinItems: n.MinItems, MaxItems: n.MaxItems}
	bad := func(what string) []Problem {
		return []Problem{{Field: name, Problem: what, Got: v, Accepted: f.Limits(), About: n.Description}}
	}
	ok := true
	switch n.Type {
	case "string":
		_, ok = v.(string)
	case "boolean":
		_, ok = v.(bool)
	case "number":
		_, ok = v.(float64)
	case "integer":
		var x float64
		x, ok = v.(float64)
		ok = ok && x == math.Trunc(x)
	case "array":
		_, ok = v.([]any)
	case "object":
		_, ok = v.(map[string]any)
	}
	if !ok {
		return bad("must be of type " + n.Type)
	}
	if len(n.Enum) > 0 && !slices.ContainsFunc(n.Enum, func(e any) bool { return e == v }) {
		return bad("not an accepted value")
	}
	switch x := v.(type) {
	case float64:
		if n.Minimum != nil && x < *n.Minimum {
			return bad("too small")
		}
		if n.Maximum != nil && x > *n.Maximum {
			return bad("too large")
		}
	case string:
		chars := len([]rune(x))
		if n.MinLength != nil && chars < *n.MinLength {
			return bad("is empty or too short")
		}
		if n.MaxLength != nil && chars > *n.MaxLength {
			return bad(fmt.Sprintf("too long (%d characters)", chars))
		}
		if n.Pattern != "" {
			if re, err := regexp.Compile(n.Pattern); err == nil && !re.MatchString(x) {
				return bad("has the wrong form")
			}
		}
	case []any:
		if n.MinItems != nil && len(x) < *n.MinItems {
			return bad("has too few items")
		}
		if n.MaxItems != nil && len(x) > *n.MaxItems {
			return bad("has too many items")
		}
		var out []Problem
		item := parseNode(n.Items)
		for i, e := range x {
			out = append(out, checkValue(item, e, fmt.Sprintf("%s[%d]", name, i))...)
		}
		return out
	case map[string]any:
		return checkObject(n, x, name+".")
	}
	return nil
}

// invalid builds the error for a payload that fails validation.
func (t *Tool) invalid(args map[string]any, cause error) *diag.Error {
	cmd := t.Command()
	e := &diag.Error{Code: "invalid_payload", Message: "the payload for " + t.Name + " is not valid; nothing was sent",
		Details: map[string]any{"tool": t.Name}, Exit: diag.ExitUsage, Err: cause, Help: "mediagen help " + cmd}
	ps := t.problems(args)
	switch {
	case len(ps) == 0:
		e.Message += ": " + cause.Error()
	case len(ps) == 1:
		e.Message += ". " + ps[0].String()
	default:
		e.Message = fmt.Sprintf("the payload for %s has %d problems; nothing was sent", t.Name, len(ps))
	}
	if len(ps) > 0 {
		e.Details["problems"] = ps
	}
	for _, p := range ps {
		if p.About != "" {
			e.Fixes = append(e.Fixes, p.Field+": "+p.About)
		}
	}
	e.Fixes = append(e.Fixes, "See every field with its type, limits and default: mediagen help "+cmd,
		"Get the JSON Schema: mediagen schema "+cmd,
		"Check a payload without sending it: add --dry-run")
	if len(t.Examples) > 0 {
		e.Fixes = append(e.Fixes, "A payload that works: "+t.Examples[0].Payload)
	}
	return e
}
