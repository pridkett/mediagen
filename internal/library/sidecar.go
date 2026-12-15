package library

import (
	"bytes"
	"encoding/json"
	"os"

	"github.com/pridkett/mediagen/internal/errs"
	"github.com/pridkett/mediagen/internal/tool"
)

// sidecar is a parsed sidecar that keeps its keys in file order, so writing
// the library block back leaves the rest of the file as it was.
type sidecar struct {
	path   string
	order  []string
	fields map[string]json.RawMessage
}

func readSidecar(path string) (*sidecar, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not read a sidecar").With("path", path)
	}
	sc := &sidecar{path: path, fields: map[string]json.RawMessage{}}
	if err := json.Unmarshal(b, &sc.fields); err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the sidecar is not a JSON object").With("path", path).
			Hint("fix the JSON by hand, or delete the sidecar and bring the file back in with `mediagen lib add`")
	}
	sc.order = tool.ObjectKeys(b)
	return sc, nil
}

func newSidecar(path string) *sidecar {
	return &sidecar{path: path, fields: map[string]json.RawMessage{}}
}

func (s *sidecar) str(k string) string {
	var v string
	if raw, ok := s.fields[k]; ok {
		_ = json.Unmarshal(raw, &v)
	}
	return v
}

func (s *sidecar) obj(k string) (map[string]any, bool) {
	raw, ok := s.fields[k]
	if !ok {
		return nil, false
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return nil, false
	}
	return m, true
}

func (s *sidecar) set(k string, v any) {
	b, _ := json.Marshal(v)
	if _, ok := s.fields[k]; !ok {
		s.order = append(s.order, k)
	}
	s.fields[k] = b
}

// write saves the sidecar indented, keys in their original order.
func (s *sidecar) write() error {
	var buf bytes.Buffer
	buf.WriteString("{\n")
	for i, k := range s.order {
		raw, ok := s.fields[k]
		if !ok {
			continue
		}
		key, _ := json.Marshal(k)
		var val bytes.Buffer
		if err := json.Indent(&val, raw, "  ", "  "); err != nil {
			val.Reset()
			val.Write(raw)
		}
		buf.WriteString("  ")
		buf.Write(key)
		buf.WriteString(": ")
		buf.Write(val.Bytes())
		if i < len(s.order)-1 {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}
	buf.WriteString("}\n")
	return writeAtomic(s.path, buf.Bytes())
}
