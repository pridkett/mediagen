// Package diag is mediagen's error type. An error says what failed, what was
// known at the time, what usually causes it and what to try next, so a person
// or an agent can act on it without reading the source. The CLI prints it as
// text or JSON; the MCP server returns the same content.
package diag

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Exit codes, documented in `mediagen help errors`.
const (
	ExitFailure     = 1   // anything not covered below
	ExitUsage       = 2   // bad command, flag or payload; nothing was sent
	ExitConfig      = 3   // a setting or credential is missing or unusable; nothing was sent
	ExitAPI         = 4   // the server answered with an error
	ExitNetwork     = 5   // the server could not be reached, or timed out
	ExitInterrupted = 130 // Ctrl-C
)

// Error is a verbose error.
type Error struct {
	// Code is a stable identifier to branch on, e.g. "invalid_api_key".
	Code string `json:"code"`
	// Message is one line saying what failed.
	Message string `json:"message"`
	// Details are facts about the failure (url, http_status, field, ...).
	Details map[string]any `json:"details,omitempty"`
	// Causes are the likely reasons, most likely first.
	Causes []string `json:"likely_causes,omitempty"`
	// Fixes are things to try, in order.
	Fixes []string `json:"next_steps,omitempty"`
	// Help is the command that documents this area.
	Help string `json:"help,omitempty"`
	// Exit is the process exit code.
	Exit int `json:"exit_code"`
	// Err is the underlying error, if any.
	Err error `json:"-"`
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Err }

// With returns a copy with one more detail.
func (e *Error) With(key string, value any) *Error {
	cp := *e
	cp.Details = maps.Clone(e.Details)
	if cp.Details == nil {
		cp.Details = map[string]any{}
	}
	cp.Details[key] = value
	return &cp
}

// DetailKeys returns the detail names in order.
func (e *Error) DetailKeys() []string { return slices.Sorted(maps.Keys(e.Details)) }

// Text is the whole error as plain text.
func (e *Error) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "error: %s [%s]\n", e.Message, e.Code)
	if len(e.Details) > 0 {
		b.WriteString("\nDetails\n")
		for _, k := range e.DetailKeys() {
			fmt.Fprintf(&b, "  %s: %v\n", k, e.Details[k])
		}
	}
	section := func(title string, items []string) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "\n%s\n", title)
		for _, it := range items {
			fmt.Fprintf(&b, "  - %s\n", it)
		}
	}
	section("Likely causes", e.Causes)
	section("Try next", e.Fixes)
	if e.Help != "" {
		fmt.Fprintf(&b, "\nMore: %s\n", e.Help)
	}
	return b.String()
}

// From returns err as an *Error, wrapping errors that aren't one already.
func From(err error) *Error {
	var d *Error
	if errors.As(err, &d) {
		return d
	}
	if errors.Is(err, context.Canceled) {
		return &Error{Code: "interrupted", Message: "interrupted before finishing", Exit: ExitInterrupted, Err: err,
			Causes: []string{"Ctrl-C, or the caller cancelled the request. A generation already sent may still be billed."}}
	}
	return &Error{Code: "failure", Message: err.Error(), Exit: ExitFailure, Err: err,
		Fixes: []string{"Run `mediagen doctor` to check settings, credentials, the connection and the output directory."},
		Help:  "mediagen help errors"}
}

// Usage is a mistake on the command line.
func Usage(code, msg string, fixes ...string) *Error {
	return &Error{Code: code, Message: msg, Fixes: fixes, Exit: ExitUsage}
}

// Closest returns the candidate most like s, or "" when none is close.
func Closest(s string, candidates []string) string {
	s = strings.ToLower(s)
	best, bestD := "", max(1, len(s)/3)+1
	for _, c := range candidates {
		lc := strings.ToLower(c)
		d := distance(s, lc)
		if len(s) >= 3 && strings.HasPrefix(lc, s) {
			d = min(d, 1)
		}
		if d < bestD {
			best, bestD = c, d
		}
	}
	return best
}

// distance counts edits, with two swapped letters as one edit.
func distance(a, b string) int {
	var prev2 []int
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				cur[j] = min(cur[j], prev2[j-2]+1)
			}
		}
		prev2, prev = prev, cur
	}
	return prev[len(b)]
}
