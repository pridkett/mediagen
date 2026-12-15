package library

import (
	"bytes"
	"encoding/json"
	"errors"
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
	sc, err := parseObject(path, b)
	if err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the sidecar is not a JSON object").With("path", path).
			Hint("fix the JSON by hand, or delete the sidecar and bring the file back in with `mediagen lib add`")
	}
	return sc, nil
}

// parseObject reads a JSON object, remembering its key order.
func parseObject(path string, b []byte) (*sidecar, error) {
	sc := &sidecar{path: path, fields: map[string]json.RawMessage{}}
	if err := json.Unmarshal(b, &sc.fields); err != nil {
		return nil, err
	}
	if sc.fields == nil {
		return nil, errors.New("null is not an object")
	}
	sc.order = tool.ObjectKeys(b)
	return sc, nil
}

// encode renders the object with its keys in order, indented by prefix.
func (s *sidecar) encode(prefix string) []byte {
	var buf bytes.Buffer
	buf.WriteString("{\n")
	n := 0
	for _, k := range s.order {
		if _, ok := s.fields[k]; ok {
			n++
		}
	}
	i := 0
	for _, k := range s.order {
		raw, ok := s.fields[k]
		if !ok {
			continue
		}
		i++
		key, _ := json.Marshal(k)
		var val bytes.Buffer
		if err := json.Indent(&val, raw, prefix+"  ", "  "); err != nil {
			val.Reset()
			val.Write(raw)
		}
		buf.WriteString(prefix + "  ")
		buf.Write(key)
		buf.WriteString(": ")
		buf.Write(val.Bytes())
		if i < n {
			buf.WriteString(",")
		}
		buf.WriteString("\n")
	}
	buf.WriteString(prefix + "}")
	return buf.Bytes()
}

func (s *sidecar) del(k string) { delete(s.fields, k) }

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
	return writeAtomic(s.path, append(s.encode(""), '\n'))
}
