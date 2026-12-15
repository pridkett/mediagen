package library

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Manifest is a game folder's manifest.json: what each shipped file is, how
// it was made, and where its raw take is kept. Fields mediagen doesn't know
// are kept as they are.
//
//	{"source": {"repo", "release", "file", "sha256"},   raw-take zip
//	 "model", "tool", "created", ...                    defaults for every clip
//	 "clips": [{"file", "sha256", "id", "prompt", "raw", "raw_sha256", ...}],
//	 "pools": {"tavern": ["tavern-1.opus", "tavern-2.opus"]}}
type Manifest struct {
	Path  string
	obj   *sidecar
	Clips []*sidecar
	Pools map[string][]string
	pools []string // pool names in file order
}

// Known clip fields; any other string or number field becomes a key:value tag
// on import (region, time, scene...).
var clipFields = []string{"file", "sha256", "id", "prompt", "text", "model", "tool", "raw", "raw_sha256",
	"seconds", "width", "height", "kind", "title", "created", "notes"}

// ReadManifest loads a manifest. A missing file is an error unless create is set.
func ReadManifest(path string, create bool) (*Manifest, error) {
	m := &Manifest{Path: path, Pools: map[string][]string{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && create {
		m.obj = newSidecar(path)
		m.obj.set("created", time.Now().Format("2006-01-02"))
		return m, nil
	}
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not read the manifest").With("path", path).
			Hint("pass the path of a game folder's manifest.json")
	}
	m.obj, err = parseObject(path, b)
	if err != nil {
		return nil, errs.Wrap(errs.Validation, err, "the manifest is not a JSON object").With("path", path)
	}
	if raw, ok := m.obj.fields["clips"]; ok {
		var list []json.RawMessage
		if err := json.Unmarshal(raw, &list); err != nil {
			return nil, errs.Wrap(errs.Validation, err, "\"clips\" is not a list").With("path", path).
				Hint("a manifest's clips are a list of objects, each with at least \"file\"")
		}
		for i, c := range list {
			o, err := parseObject(path, c)
			if err != nil || o.str("file") == "" {
				return nil, errs.New(errs.Validation, "clip %d has no \"file\"", i+1).With("path", path).
					Hint("every clip is an object with at least \"file\": the name of the shipped file, next to the manifest")
			}
			m.Clips = append(m.Clips, o)
		}
	} else if _, ok := m.obj.fields["files"]; ok {
		return nil, errs.New(errs.Validation, "this manifest lists \"files\", not \"clips\"").With("path", path).
			Hint("mediagen reads the format in `mediagen help manifests`: a \"clips\" list of {file, sha256, prompt, ...}")
	}
	if raw, ok := m.obj.fields["pools"]; ok {
		if err := json.Unmarshal(raw, &m.Pools); err != nil {
			return nil, errs.Wrap(errs.Validation, err, "\"pools\" is not an object of lists").With("path", path).
				Hint(`pools look like {"tavern": ["tavern-1.opus", "tavern-2.opus"]}`)
		}
		m.pools = tagKeys(raw)
	}
	return m, nil
}

func tagKeys(raw json.RawMessage) []string {
	o, err := parseObject("", raw)
	if err != nil {
		return nil
	}
	return o.order
}

// Dir is the folder the manifest's files live in.
func (m *Manifest) Dir() string { return filepath.Dir(m.Path) }

// Default returns a top-level field that applies to every clip ("model", "tool").
func (m *Manifest) Default(k string) string { return m.obj.str(k) }

// Clip finds a clip by library id, raw hash, file hash or file name.
func (m *Manifest) Clip(id, sha, file string) *sidecar {
	for _, c := range m.Clips {
		if id != "" && c.str("id") == id {
			return c
		}
	}
	for _, c := range m.Clips {
		if sha != "" && (c.str("raw_sha256") == sha || c.str("sha256") == sha) {
			return c
		}
	}
	for _, c := range m.Clips {
		if file != "" && c.str("file") == file {
			return c
		}
	}
	return nil
}

// AddToPool puts a file in a pool (once).
func (m *Manifest) AddToPool(pool, file string) {
	if !slices.Contains(m.pools, pool) {
		m.pools = append(m.pools, pool)
	}
	if !slices.Contains(m.Pools[pool], file) {
		m.Pools[pool] = append(m.Pools[pool], file)
	}
}

// Write saves the manifest, keeping unknown fields and key order.
func (m *Manifest) Write() error {
	var clips bytes.Buffer
	clips.WriteString("[")
	for i, c := range m.Clips {
		if i > 0 {
			clips.WriteString(",")
		}
		var compact bytes.Buffer
		_ = json.Compact(&compact, c.encode(""))
		clips.Write(compact.Bytes())
	}
	clips.WriteString("]")
	m.obj.fields["clips"] = clips.Bytes()
	if !slices.Contains(m.obj.order, "clips") {
		m.obj.order = append(m.obj.order, "clips")
	}
	if len(m.Pools) > 0 {
		p := newSidecar("")
		for _, name := range m.pools {
			if files, ok := m.Pools[name]; ok {
				p.set(name, files)
			}
		}
		for _, name := range sortedNames(m.Pools) {
			if !slices.Contains(p.order, name) {
				p.set(name, m.Pools[name])
			}
		}
		var compact bytes.Buffer
		_ = json.Compact(&compact, p.encode(""))
		m.obj.set("pools", json.RawMessage(compact.Bytes()))
	}
	m.obj.path = m.Path
	return m.obj.write()
}

func sortedNames[V any](mp map[string]V) []string {
	out := make([]string, 0, len(mp))
	for k := range mp {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// GameOf finds the game a folder belongs to: the git checkout it is in.
// It returns the checkout's folder name and the path relative to it. Outside
// a checkout, the folder's own name is used.
func GameOf(path string) (game, rel string) {
	abs, _ := filepath.Abs(path)
	for dir := filepath.Dir(abs); ; dir = filepath.Dir(dir) {
		if st, err := os.Stat(filepath.Join(dir, ".git")); err == nil && (st.IsDir() || st.Mode().IsRegular()) {
			r, _ := filepath.Rel(dir, abs)
			return filepath.Base(dir), filepath.ToSlash(r)
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	return filepath.Base(filepath.Dir(abs)), filepath.Base(abs)
}

// addUse records that a game uses an item, once.
func (l *Library) addUse(it *Item, u Use) error {
	m := it.Meta
	for i, x := range m.UsedIn {
		if x.Game == u.Game && x.Manifest == u.Manifest && x.File == u.File {
			if x.Path == u.Path || u.Path == "" {
				return nil
			}
			m.UsedIn[i].Path = u.Path
			return l.writeMeta(it, m)
		}
	}
	m.UsedIn = append(m.UsedIn, u)
	return l.writeMeta(it, m)
}

// ImportReport says what an import did.
type ImportReport struct {
	Manifest string        `json:"manifest"`
	Game     string        `json:"game"`
	Clips    int           `json:"clips"`
	Matched  []ImportMatch `json:"matched,omitempty"`
	Imported []ImportMatch `json:"imported,omitempty"`
	Missing  []string      `json:"missing,omitempty"`
}

// ImportMatch pairs a clip with its library item.
type ImportMatch struct {
	File string `json:"file"`
	ID   string `json:"id"`
	By   string `json:"matched_by,omitempty"`
}

// Import reads a game's manifest and links each clip to a library item:
// by id, then raw take hash, then shipped file hash. A clip with no match
// whose file is next to the manifest is copied into the library (under
// imported/<game>/) with its prompt, model and extra fields as tags, unless
// dryRun is set. Every matched or imported item records that the game uses it.
func (l *Library) Import(path, game string, dryRun bool) (*ImportReport, error) {
	m, err := ReadManifest(path, false)
	if err != nil {
		return nil, err
	}
	g, rel := GameOf(path)
	if game == "" {
		game = g
	}
	rep := &ImportReport{Manifest: m.Path, Game: game, Clips: len(m.Clips)}
	byHash := map[string]*Item{}
	for _, it := range l.items {
		byHash[it.SHA256] = it
	}
	for _, c := range m.Clips {
		file := c.str("file")
		var it *Item
		by := ""
		if id := c.str("id"); id != "" {
			if x, ok := l.items[id]; ok {
				it, by = x, "id"
			}
		}
		if it == nil {
			if x, ok := byHash[c.str("raw_sha256")]; ok {
				it, by = x, "raw_sha256"
			}
		}
		if it == nil {
			if x, ok := byHash[c.str("sha256")]; ok {
				it, by = x, "sha256"
			}
		}
		shipped := filepath.Join(m.Dir(), file)
		if it == nil {
			if sum, err := hashFile(shipped); err == nil {
				if x, ok := byHash[sum]; ok {
					it, by = x, "file contents"
				}
			}
		}
		use := Use{Game: game, Manifest: rel, File: file, Path: m.Path}
		if it != nil {
			rep.Matched = append(rep.Matched, ImportMatch{File: file, ID: it.ID, By: by})
			if !dryRun {
				if err := l.addUse(it, use); err != nil {
					return nil, err
				}
			}
			continue
		}
		if _, err := os.Stat(shipped); err != nil {
			rep.Missing = append(rep.Missing, file)
			continue
		}
		if dryRun {
			rep.Imported = append(rep.Imported, ImportMatch{File: file})
			continue
		}
		it, err := l.importClip(m, c, shipped, game, filepath.Dir(rel))
		if err != nil {
			return nil, err
		}
		if err := l.addUse(it, use); err != nil {
			return nil, err
		}
		byHash[it.SHA256] = it
		rep.Imported = append(rep.Imported, ImportMatch{File: file, ID: it.ID})
	}
	return rep, nil
}

// importClip copies a shipped file into the library with a sidecar built
// from its manifest entry.
func (l *Library) importClip(m *Manifest, c *sidecar, shipped, game, relDir string) (*Item, error) {
	dir := filepath.Join(l.Root, "imported", game, filepath.FromSlash(relDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not create a folder").With("path", dir)
	}
	dst, err := freeName(dir, filepath.Base(shipped))
	if err != nil {
		return nil, err
	}
	if err := copyFile(shipped, dst); err != nil {
		return nil, err
	}
	toolName := firstNonEmpty(c.str("tool"), m.Default("tool"))
	toolName = strings.TrimPrefix(toolName, "mediagen ")
	prompt := firstNonEmpty(c.str("prompt"), c.str("text"), m.Default("prompt"))
	model := firstNonEmpty(c.str("model"), m.Default("model"))
	kind := c.str("kind")
	if kind == "" {
		kind = toolKinds[toolName]
	}
	if kind == "" {
		if strings.HasPrefix(MediaType(dst), "image/") {
			kind = "image"
		} else {
			kind = "other"
		}
	}
	var tags []string
	for _, k := range c.order {
		if slices.Contains(clipFields, k) {
			continue
		}
		var v any
		_ = json.Unmarshal(c.fields[k], &v)
		switch x := v.(type) {
		case string:
			if t := k + ":" + x; CheckTag(t) == nil {
				tags = append(tags, t)
			}
		case float64:
			if t := k + ":" + jsonText(x); CheckTag(t) == nil {
				tags = append(tags, t)
			}
		}
	}
	sc := newSidecar(sidecarFor(dst))
	if toolName != "" {
		sc.set("tool", toolName)
	}
	if prompt != "" {
		sc.set("prompt", prompt)
	}
	if model != "" {
		sc.set("model", model)
	}
	sc.set("file", filepath.Base(dst))
	sc.set("created", firstNonEmpty(c.str("created"), m.Default("created"), time.Now().Format(time.RFC3339)))
	if src, ok := m.obj.obj("source"); ok {
		sc.set("raw_source", map[string]any{"release": src["release"], "repo": src["repo"], "raw": c.str("raw"), "raw_sha256": c.str("raw_sha256")})
	}
	sc.set("library", Meta{Kind: kind, Title: c.str("title"), Tags: tags, Source: "manifest:" + game, Status: "keep"})
	if err := sc.write(); err != nil {
		return nil, err
	}
	if _, err := l.Scan(); err != nil {
		return nil, err
	}
	it, err := l.Get(dst)
	if err != nil {
		return nil, err
	}
	return it, l.writeMeta(it, it.Meta)
}

func firstNonEmpty(s ...string) string {
	for _, x := range s {
		if x != "" {
			return x
		}
	}
	return ""
}

func jsonText(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// dropUse removes the record that a manifest uses an item's file.
func (l *Library) dropUse(it *Item, manifest, file string) error {
	m := it.Meta
	n := len(m.UsedIn)
	m.UsedIn = slices.DeleteFunc(slices.Clone(m.UsedIn), func(u Use) bool { return u.Path == manifest && u.File == file })
	if len(m.UsedIn) == n {
		return nil
	}
	return l.writeMeta(it, m)
}
