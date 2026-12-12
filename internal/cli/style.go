package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"

	"golang.org/x/term"
)

// stream is an output with its own idea of colour and width, because stdout
// may be piped while stderr is still a terminal.
type stream struct {
	w     io.Writer
	tty   bool
	color bool
	width int
}

func newStream(f *os.File, mode string) *stream {
	s := &stream{w: f, tty: term.IsTerminal(int(f.Fd())), width: 80}
	if s.tty {
		if w, _, err := term.GetSize(int(f.Fd())); err == nil && w > 0 {
			s.width = min(max(w, 50), 110)
		}
	}
	s.setColor(mode)
	return s
}

// setColor applies --color. In auto, NO_COLOR and TERM=dumb turn colour off
// and FORCE_COLOR turns it on without a terminal.
func (s *stream) setColor(mode string) {
	switch {
	case mode == "always":
		s.color = true
	case mode == "never":
		s.color = false
	case os.Getenv("NO_COLOR") != "":
		s.color = false
	case os.Getenv("FORCE_COLOR") != "" && os.Getenv("FORCE_COLOR") != "0":
		s.color = true
	default:
		s.color = s.tty && os.Getenv("TERM") != "dumb"
	}
}

func (s *stream) printf(format string, a ...any) { fmt.Fprintf(s.w, format, a...) }

func (s *stream) paint(code, v string) string {
	if !s.color || v == "" {
		return v
	}
	return "\x1b[" + code + "m" + v + "\x1b[0m"
}

func (s *stream) bold(v string) string    { return s.paint("1", v) }
func (s *stream) dim(v string) string     { return s.paint("2", v) }
func (s *stream) red(v string) string     { return s.paint("1;31", v) }
func (s *stream) green(v string) string   { return s.paint("32", v) }
func (s *stream) yellow(v string) string  { return s.paint("33", v) }
func (s *stream) cyan(v string) string    { return s.paint("36", v) }
func (s *stream) heading(v string) string { return s.paint("1;36", v) }

var codeSpan = regexp.MustCompile("`[^`]+`")

// inline colours `code`; without colour the backquotes stay.
func (s *stream) inline(v string) string {
	if !s.color {
		return v
	}
	return codeSpan.ReplaceAllStringFunc(v, func(c string) string { return s.paint("32", strings.Trim(c, "`")) })
}

// para wraps text to the stream's width with a hanging indent. first is
// printed before the first line and must already be indented.
func (s *stream) para(first, indent, text string) {
	if strings.Contains(text, "export ") || strings.Contains(text, `'{"`) || strings.Contains(text, `works: {"`) || strings.Contains(text, "curl ") {
		s.printf("%s%s\n", first, s.inline(text)) // a command to copy stays on one line
		return
	}
	s.printf("%s%s\n", first, s.inline(wrap(text, s.width-len(indent), indent, visible(first)-len(indent))))
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// visible is the printed width of s.
func visible(s string) int { return len([]rune(ansi.ReplaceAllString(s, ""))) }

var (
	jsonKey = regexp.MustCompile(`^(\s*)("(?:[^"\\]|\\.)*")(: )`)
	jsonLit = regexp.MustCompile(`^(-?\d[\d.eE+-]*|true|false|null)(,?)$`)
)

// json writes v as one JSON document: compact when piped, indented on a
// terminal, coloured when colour is on.
func (s *stream) json(v any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false) // commands in help and errors stay readable
	if s.tty || s.color {
		enc.SetIndent("", "  ")
	}
	if err := enc.Encode(v); err != nil {
		return err
	}
	if !s.color {
		_, err := s.w.Write(buf.Bytes())
		return err
	}
	for _, line := range strings.Split(strings.TrimRight(buf.String(), "\n"), "\n") {
		key := ""
		if m := jsonKey.FindStringSubmatch(line); m != nil {
			key, line = m[1]+s.cyan(m[2])+m[3], line[len(m[0]):]
		} else {
			trimmed := strings.TrimLeft(line, " ")
			key, line = line[:len(line)-len(trimmed)], trimmed
		}
		switch {
		case strings.HasPrefix(line, `"`):
			body := strings.TrimSuffix(line, ",")
			line = s.green(body) + line[len(body):]
		case jsonLit.MatchString(line):
			body := strings.TrimSuffix(line, ",")
			line = s.yellow(body) + line[len(body):]
		}
		s.printf("%s%s\n", key, line)
	}
	return nil
}

// wrap breaks s into lines of width, the first starting at column col.
func wrap(s string, width int, indent string, col int) string {
	var b strings.Builder
	for i, w := range strings.Fields(s) {
		n := len([]rune(w))
		if i > 0 && col+1+n > width {
			b.WriteString("\n" + indent)
			col = 0
		} else if i > 0 {
			b.WriteByte(' ')
			col++
		}
		b.WriteString(w)
		col += n
	}
	return b.String()
}
