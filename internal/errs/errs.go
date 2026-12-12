// Package errs is mediagen's error type. Every error a user or agent sees
// says what failed, the facts around it, and what to try next, so nobody has
// to guess. Errors render as text (coloured on a terminal) or as JSON.
package errs

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Kind classifies an error. Each kind has its own exit code.
type Kind string

const (
	Usage      Kind = "usage"      // bad command line
	Validation Kind = "validation" // arguments don't match the tool's schema
	Config     Kind = "config"     // missing or unusable settings / credentials
	Auth       Kind = "auth"       // the server rejected the key
	Upstream   Kind = "upstream"   // the proxy or provider returned an error
	Network    Kind = "network"    // could not reach the server
	IO         Kind = "io"         // local files
	Internal   Kind = "internal"   // a bug in mediagen
)

// ExitCodes maps kinds to process exit codes (documented in `mediagen help errors`).
var ExitCodes = []struct {
	Code int
	Kind Kind
	Desc string
}{
	{0, "", "success"},
	{1, Internal, "unexpected internal error (a bug; please report it)"},
	{2, Usage, "bad command line: unknown command or flag, unreadable payload"},
	{3, Validation, "arguments do not match the tool's JSON Schema"},
	{4, Config, "configuration problem: missing key, bad URL, 1Password lookup failed"},
	{5, Auth, "the proxy or provider rejected the credentials (HTTP 401/403)"},
	{6, Upstream, "the proxy or provider returned an error (HTTP 4xx/5xx)"},
	{7, Network, "could not connect: DNS, TLS, timeout, connection refused"},
	{8, IO, "could not read an input file or write an output file"},
}

// ExitCode for a kind.
func ExitCode(k Kind) int {
	for _, e := range ExitCodes {
		if e.Kind == k && e.Code != 0 {
			return e.Code
		}
	}
	return 1
}

// Field is one fact about an error, kept in order.
type Field struct {
	Name  string
	Value any
}

// Error is a verbose, structured error.
type Error struct {
	Kind    Kind
	Message string
	Fields  []Field
	Hints   []string
	Cause   error
}

func (e *Error) Error() string {
	if e.Cause != nil {
		return e.Message + ": " + e.Cause.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Cause }

// With appends a fact and returns e.
func (e *Error) With(name string, value any) *Error {
	if value == nil || value == "" {
		return e
	}
	e.Fields = append(e.Fields, Field{name, value})
	return e
}

// Hint appends advice and returns e.
func (e *Error) Hint(format string, args ...any) *Error {
	e.Hints = append(e.Hints, fmt.Sprintf(format, args...))
	return e
}

// New makes an error.
func New(kind Kind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// Wrap makes an error with a cause.
func Wrap(kind Kind, cause error, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...), Cause: cause}
}

// As returns err as *Error, wrapping a plain error as Internal.
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Kind: Internal, Message: err.Error()}
}

// Painter colours text; the CLI passes its own, MCP passes Plain.
type Painter struct {
	Bold, Dim, Red, Yellow, Cyan func(string) string
}

func id(s string) string { return s }

// Plain renders without colour.
var Plain = Painter{id, id, id, id, id}

// Render formats the error for people and agents reading text.
func (e *Error) Render(p Painter) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s\n", p.Red(p.Bold("error["+string(e.Kind)+"]:")), p.Bold(e.Message))
	if e.Cause != nil {
		fmt.Fprintf(&b, "  %s %s\n", p.Dim(pad("cause")), e.Cause.Error())
	}
	for _, f := range e.Fields {
		v := fmt.Sprint(f.Value)
		switch reflect.ValueOf(f.Value).Kind() {
		case reflect.Map, reflect.Slice, reflect.Array, reflect.Struct:
			if j, err := json.Marshal(f.Value); err == nil {
				v = string(j)
			}
		}
		lines := strings.Split(strings.TrimRight(v, "\n"), "\n")
		fmt.Fprintf(&b, "  %s %s\n", p.Dim(pad(f.Name)), lines[0])
		for _, l := range lines[1:] {
			fmt.Fprintf(&b, "  %s %s\n", strings.Repeat(" ", len(pad(f.Name))), l)
		}
	}
	if len(e.Hints) > 0 {
		fmt.Fprintf(&b, "\n%s\n", p.Yellow(p.Bold("how to fix:")))
		for _, h := range e.Hints {
			fmt.Fprintf(&b, "  %s %s\n", p.Yellow("•"), h)
		}
	}
	fmt.Fprintf(&b, "\n%s\n", p.Dim(fmt.Sprintf("exit code %d · `mediagen help errors` explains error kinds · `mediagen doctor` checks your setup", ExitCode(e.Kind))))
	return b.String()
}

func pad(s string) string {
	if len(s) >= 14 {
		return s + ":"
	}
	return s + ":" + strings.Repeat(" ", 14-len(s))
}

// JSON is the machine-readable form: {"error": {...}}.
func (e *Error) JSON() map[string]any {
	fields := map[string]any{}
	for _, f := range e.Fields {
		fields[f.Name] = f.Value
	}
	out := map[string]any{
		"kind":      e.Kind,
		"message":   e.Message,
		"exit_code": ExitCode(e.Kind),
	}
	if e.Cause != nil {
		out["cause"] = e.Cause.Error()
	}
	if len(fields) > 0 {
		out["details"] = fields
	}
	if len(e.Hints) > 0 {
		out["hints"] = e.Hints
	}
	return map[string]any{"error": out}
}
