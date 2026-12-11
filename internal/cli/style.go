package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strings"
)

func isTTY(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

var color = isTTY(os.Stdout) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"

func paint(code, s string) string {
	if !color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func bold(s string) string   { return paint("1", s) }
func dim(s string) string    { return paint("2", s) }
func red(s string) string    { return paint("31", s) }
func green(s string) string  { return paint("32", s) }
func yellow(s string) string { return paint("33", s) }

var (
	jsonKey    = regexp.MustCompile(`^(\s*)("(?:[^"\\]|\\.)*")(:)`)
	jsonString = regexp.MustCompile(`"(?:[^"\\]|\\.)*"`)
	jsonLit    = regexp.MustCompile(`\b(-?\d+(?:\.\d+)?(?:[eE][+-]?\d+)?|true|false|null)\b`)
)

// printJSON writes v as JSON: compact when piped, indented and coloured on a TTY.
func printJSON(v any) error {
	if !isTTY(os.Stdout) {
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
			key = line[:m[2]] + paint("36", line[m[4]:m[5]]) + ":"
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
