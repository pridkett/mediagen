package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/pridkett/mediagen/internal/errs"
)

func isTTY(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

func colorAllowed() bool {
	return os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// Colour is on for a stream when it is a terminal (and NO_COLOR is unset),
// unless --color / --no-color says otherwise.
var (
	forced     *bool
	color      = isTTY(os.Stdout) && colorAllowed()
	colorError = isTTY(os.Stderr) && colorAllowed()
)

func setColor(on bool) {
	forced = &on
	color, colorError = on, on
}

func paintWith(enabled bool, code, s string) string {
	if !enabled || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func paint(code, s string) string { return paintWith(color, code, s) }

func bold(s string) string    { return paint("1", s) }
func dim(s string) string     { return paint("2", s) }
func red(s string) string     { return paint("31", s) }
func green(s string) string   { return paint("32", s) }
func yellow(s string) string  { return paint("33", s) }
func cyan(s string) string    { return paint("36", s) }
func magenta(s string) string { return paint("35", s) }

func stderrPainter() errs.Painter {
	p := func(code string) func(string) string {
		return func(s string) string { return paintWith(colorError, code, s) }
	}
	return errs.Painter{Bold: p("1"), Dim: p("2"), Red: p("31"), Yellow: p("33"), Cyan: p("36")}
}

var (
	jsonKey    = regexp.MustCompile(`^(\s*)("(?:[^"\\]|\\.)*")(:)`)
	jsonString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	jsonLit    = regexp.MustCompile(`\b(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null)\b`)
)

// printJSON writes v as JSON: compact when piped, indented (and coloured,
// unless NO_COLOR / --no-color) on a terminal.
func printJSON(v any) error {
	tty := isTTY(os.Stdout) || (forced != nil && *forced)
	if !tty {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		_, err = fmt.Println(string(b))
		return err
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if !color {
		_, err = fmt.Println(string(b))
		return err
	}
	for _, line := range strings.Split(string(b), "\n") {
		key := ""
		if m := jsonKey.FindStringSubmatchIndex(line); m != nil {
			key = line[m[2]:m[3]] + paint("36", line[m[4]:m[5]]) + ":"
			line = line[m[1]:]
		}
		if jsonString.MatchString(line) {
			line = jsonString.ReplaceAllStringFunc(line, func(s string) string { return paint("32", s) })
		} else {
			line = jsonLit.ReplaceAllStringFunc(line, func(s string) string { return paint("33", s) })
		}
		fmt.Println(key + line)
	}
	return nil
}

// wrap word-wraps s to width, indenting continuation lines. Lines that start
// with two spaces are preformatted (tables, command lists) and kept as they are.
func wrap(s string, width int, indent string) string {
	var b strings.Builder
	for pi, para := range strings.Split(s, "\n") {
		if pi > 0 {
			b.WriteString("\n" + indent)
		}
		if strings.HasPrefix(para, "  ") {
			b.WriteString(para)
			continue
		}
		col := 0
		for _, w := range strings.Fields(para) {
			if col > 0 && col+1+len(w) > width {
				b.WriteString("\n" + indent)
				col = 0
			} else if col > 0 {
				b.WriteByte(' ')
				col++
			}
			b.WriteString(w)
			col += len(w)
		}
	}
	return b.String()
}

var codeSpan = regexp.MustCompile("`[^`]+`")

// styleText colours a help/topic text: "# " headings bold, "$ " command
// lines cyan, `code` spans cyan, "! " warnings yellow.
func styleText(s string) string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimLeft(line, " ")
		ind := line[:len(line)-len(t)]
		switch {
		case ind == "" && strings.HasPrefix(t, "# "):
			line = ind + bold(strings.ToUpper(strings.TrimPrefix(t, "# ")))
		case strings.HasPrefix(t, "$ "):
			line = ind + dim("$ ") + cyan(strings.TrimPrefix(t, "$ "))
		case strings.HasPrefix(t, "! "):
			line = ind + yellow("! "+strings.TrimPrefix(t, "! "))
		default:
			line = codeSpan.ReplaceAllStringFunc(line, func(c string) string { return cyan(c) })
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}
