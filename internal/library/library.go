// Package library turns mediagen's output folder into a searchable media
// library. Each item is a media file plus the JSON sidecar next to it; the
// sidecar is the source of truth and the library only adds a "library" block
// to it. The index under <root>/.mediagen/ is a cache that can be deleted at
// any time and is rebuilt from the sidecars.
package library

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Kinds an item can have.
var Kinds = []string{"image", "music", "sfx", "speech", "other"}

// Statuses an item can have. "candidate" is the default for new items;
// "reject" and "replaced" are hidden from searches unless asked for.
var Statuses = []string{"candidate", "keep", "reject", "replaced"}

// toolKinds maps the generating tool to the item kind.
var toolKinds = map[string]string{
	"image_generate":        "image",
	"image_edit":            "image",
	"google_image_generate": "image",
	"google_image_edit":     "image",
	"google_image_upscale":  "image",
	"music_compose":         "music",
	"sound_effect":          "sfx",
	"speech":                "speech",
}

// Use records one place a game uses an item.
type Use struct {
	Game     string `json:"game"`
	Manifest string `json:"manifest,omitempty"` // relative to the game's checkout
	File     string `json:"file,omitempty"`
	Path     string `json:"path,omitempty"` // the manifest's absolute path on this machine
}

// Meta is the "library" block in a sidecar: what a person or agent added.
type Meta struct {
	ID        string   `json:"id,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Title     string   `json:"title,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Status    string   `json:"status,omitempty"`
	Rating    int      `json:"rating,omitempty"`
	Start     float64  `json:"start,omitempty"`      // seconds in, where a loop or sound begins
	End       float64  `json:"end,omitempty"`        // where a loop jumps back to Start; 0 = not set
	LoopMatch float64  `json:"loop_match,omitempty"` // how alike the two are, when mediagen chose them
	Notes     string   `json:"notes,omitempty"`
	Source    string   `json:"source,omitempty"`
	Group     string   `json:"group,omitempty"`
	VariantOf string   `json:"variant_of,omitempty"`
	Role      string   `json:"role,omitempty"`
	UsedIn    []Use    `json:"used_in,omitempty"`
}

// Item is one media file in the library.
type Item struct {
	ID      string `json:"id"`
	Path    string `json:"path"`     // absolute
	RelPath string `json:"rel_path"` // relative to the library root
	Sidecar string `json:"sidecar"`  // absolute
	SHA256  string `json:"sha256"`
	Bytes   int64  `json:"bytes"`
	Probe
	Kind    string         `json:"kind"`
	Tool    string         `json:"tool,omitempty"`
	Model   string         `json:"model,omitempty"`
	Prompt  string         `json:"prompt,omitempty"`
	Created string         `json:"created,omitempty"`
	Meta    Meta           `json:"library"`
	Request map[string]any `json:"request,omitempty"`
}

// Status returns the item's status, "candidate" when unset.
func (it *Item) Status() string {
	if it.Meta.Status == "" {
		return "candidate"
	}
	return it.Meta.Status
}

// Games lists the distinct games that use the item.
func (it *Item) Games() []string {
	seen := map[string]bool{}
	var out []string
	for _, u := range it.Meta.UsedIn {
		if u.Game != "" && !seen[u.Game] {
			seen[u.Game] = true
			out = append(out, u.Game)
		}
	}
	return out
}

// Library is an opened library folder.
type Library struct {
	Root  string
	items map[string]*Item // by id
	cache map[string]cacheEntry
	// Duplicates are files with the same content as an indexed item.
	Duplicates map[string][]string
	// Untracked are media files with no sidecar (`lib add` brings them in).
	Untracked []string
}

type cacheEntry struct {
	Size        int64     `json:"size"`
	ModTime     time.Time `json:"mtime"`
	SidecarTime time.Time `json:"sidecar_mtime"`
	Item        *Item     `json:"item"`
}

const indexVersion = 1

type indexFile struct {
	Version int                   `json:"version"`
	Root    string                `json:"root"`
	Entries map[string]cacheEntry `json:"entries"` // by rel path of the media file
}

// IndexPath is where the cache lives.
func IndexPath(root string) string { return filepath.Join(root, ".mediagen", "index.json") }

// Open reads the index cache (if any) and refreshes it from disk.
func Open(root string) (*Library, *ScanReport, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, nil, errs.Wrap(errs.IO, err, "could not resolve the library root").With("root", root)
	}
	st, err := os.Stat(abs)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, errs.New(errs.Config, "the library folder does not exist").With("root", abs).
			Hint("generate something first (files land in the output directory), or create the folder").
			Hint("the library root is library.root in the config file or $MEDIAGEN_LIBRARY_ROOT; it defaults to output_dir")
	}
	if err != nil || !st.IsDir() {
		return nil, nil, errs.New(errs.Config, "the library root is not a folder").With("root", abs).
			Hint("set library.root in the config file or $MEDIAGEN_LIBRARY_ROOT to a folder")
	}
	l := &Library{Root: abs, cache: map[string]cacheEntry{}}
	if b, err := os.ReadFile(IndexPath(abs)); err == nil {
		var idx indexFile
		if json.Unmarshal(b, &idx) == nil && idx.Version == indexVersion && idx.Root == abs {
			l.cache = idx.Entries
		}
	}
	rep, err := l.Scan()
	if err != nil {
		return nil, nil, err
	}
	return l, rep, nil
}

// ScanReport says what a scan found.
type ScanReport struct {
	Root       string              `json:"root"`
	Items      int                 `json:"items"`
	New        int                 `json:"new"`
	Changed    int                 `json:"changed"`
	Removed    int                 `json:"removed"`
	Hashed     int                 `json:"hashed"`
	Untracked  []string            `json:"untracked,omitempty"`
	Duplicates map[string][]string `json:"duplicates,omitempty"`
	Index      string              `json:"index"`
	Took       string              `json:"took"`
}

// Scan walks the root, rereading only files whose size or modification time
// changed since the cached entry, and saves the cache.
func (l *Library) Scan() (*ScanReport, error) {
	start := time.Now()
	rep := &ScanReport{Root: l.Root, Index: IndexPath(l.Root)}
	next := map[string]cacheEntry{}
	l.items = map[string]*Item{}
	l.Duplicates = map[string][]string{}
	l.Untracked = nil
	err := filepath.WalkDir(l.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // unreadable entries are skipped
		}
		if d.IsDir() {
			if path != l.Root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if MediaType(path) == "" || strings.HasPrefix(d.Name(), ".") {
			return nil
		}
		side := sidecarFor(path)
		sst, err := os.Stat(side)
		if err != nil {
			rel, _ := filepath.Rel(l.Root, path)
			l.Untracked = append(l.Untracked, rel)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(l.Root, path)
		old, ok := l.cache[rel]
		var it *Item
		if ok && old.Item != nil && old.Size == info.Size() && old.ModTime.Equal(info.ModTime()) && old.SidecarTime.Equal(sst.ModTime()) {
			it = old.Item
			it.Path, it.Sidecar = path, side
		} else {
			hashed := !ok || old.Size != info.Size() || !old.ModTime.Equal(info.ModTime())
			it, err = l.load(path, side, rel, info, old, hashed)
			if errors.Is(err, errOtherFile) {
				l.Untracked = append(l.Untracked, rel)
				return nil
			}
			if err != nil {
				return nil // a broken sidecar is reported by `lib show`, not fatal to a scan
			}
			if hashed {
				rep.Hashed++
			}
			if ok {
				rep.Changed++
			} else {
				rep.New++
			}
		}
		next[rel] = cacheEntry{Size: info.Size(), ModTime: info.ModTime(), SidecarTime: sst.ModTime(), Item: it}
		if prev, dup := l.items[it.ID]; dup {
			l.Duplicates[it.ID] = append(l.Duplicates[it.ID], it.RelPath)
			_ = prev
			return nil
		}
		l.items[it.ID] = it
		return nil
	})
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not scan the library").With("root", l.Root)
	}
	for rel := range l.cache {
		if _, ok := next[rel]; !ok {
			rep.Removed++
		}
	}
	l.cache = next
	rep.Items = len(l.items)
	rep.Untracked = l.Untracked
	if len(l.Duplicates) > 0 {
		rep.Duplicates = l.Duplicates
	}
	if rep.New+rep.Changed+rep.Removed > 0 {
		if err := l.saveIndex(); err != nil {
			return nil, err
		}
	}
	rep.Took = time.Since(start).Round(time.Millisecond).String()
	return rep, nil
}

func (l *Library) saveIndex() error {
	b, err := json.Marshal(indexFile{Version: indexVersion, Root: l.Root, Entries: l.cache})
	if err != nil {
		return errs.Wrap(errs.Internal, err, "could not encode the library index")
	}
	return writeAtomic(IndexPath(l.Root), b)
}

// errOtherFile: the sidecar next to a file names a different file (same stem,
// other extension), so the file has no sidecar of its own.
var errOtherFile = errors.New("sidecar belongs to another file")

// sidecarFor is the JSON file next to a media file (same stem).
func sidecarFor(path string) string {
	return strings.TrimSuffix(path, filepath.Ext(path)) + ".json"
}

// load builds an item from its files. When hashed is false the cached hash
// and probe are reused (only the sidecar changed).
func (l *Library) load(path, side, rel string, info fs.FileInfo, old cacheEntry, hashed bool) (*Item, error) {
	sc, err := readSidecar(side)
	if err != nil {
		return nil, err
	}
	if f := sc.str("file"); f != "" && f != filepath.Base(path) {
		return nil, errOtherFile
	}
	it := &Item{Path: path, RelPath: rel, Sidecar: side, Bytes: info.Size()}
	if !hashed && old.Item != nil {
		it.SHA256, it.Probe = old.Item.SHA256, old.Item.Probe
	} else {
		sum, err := hashFile(path)
		if err != nil {
			return nil, err
		}
		it.SHA256 = sum
		it.Probe = ProbeFile(path)
	}
	it.ID = it.SHA256[:12]
	fill(it, sc)
	return it, nil
}

// fill copies what the library shows from a parsed sidecar.
func fill(it *Item, sc *sidecar) {
	it.Tool = sc.str("tool")
	it.Created = sc.str("created")
	if req, ok := sc.obj("request"); ok {
		it.Request = req
		for _, k := range []string{"prompt", "text"} {
			if s, ok := req[k].(string); ok && s != "" {
				it.Prompt = s
				break
			}
		}
		if m, ok := req["model"].(string); ok {
			it.Model = m
		}
	}
	if resp, ok := sc.obj("response"); ok && it.Model == "" {
		if m, ok := resp["model"].(string); ok {
			it.Model = m
		}
	}
	if it.Prompt == "" {
		it.Prompt = sc.str("prompt")
	}
	if it.Model == "" {
		it.Model = sc.str("model")
	}
	var m Meta
	if raw, ok := sc.fields["library"]; ok {
		_ = json.Unmarshal(raw, &m)
	}
	it.Meta = m
	it.Kind = m.Kind
	if it.Kind == "" {
		it.Kind = toolKinds[it.Tool]
	}
	if it.Kind == "" {
		if strings.HasPrefix(it.MIMEType, "image/") {
			it.Kind = "image"
		} else {
			it.Kind = "other"
		}
	}
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", errs.Wrap(errs.IO, err, "could not read a media file").With("path", path)
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", errs.Wrap(errs.IO, err, "could not read a media file").With("path", path)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Items returns every item, newest first.
func (l *Library) Items() []*Item {
	out := make([]*Item, 0, len(l.items))
	for _, it := range l.items {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created != out[j].Created {
			return out[i].Created > out[j].Created
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out
}

// Get finds an item by id, a unique id prefix (4+ characters), or a path
// (absolute, or relative to the root or the working directory).
func (l *Library) Get(ref string) (*Item, error) {
	ref = strings.TrimSpace(ref)
	if it, ok := l.items[ref]; ok {
		return it, nil
	}
	for _, p := range []string{ref, filepath.Join(l.Root, ref)} {
		abs, err := filepath.Abs(p)
		if err != nil {
			continue
		}
		for _, it := range l.items {
			if it.Path == abs || it.Sidecar == abs {
				return it, nil
			}
		}
	}
	if !strings.ContainsAny(ref, `/\`) {
		var found []*Item
		for _, it := range l.items {
			if filepath.Base(it.Path) == ref {
				found = append(found, it)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
	}
	if len(ref) >= 4 && isHex(ref) {
		var found []*Item
		for id, it := range l.items {
			if strings.HasPrefix(id, ref) {
				found = append(found, it)
			}
		}
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			var ids []string
			for _, it := range found {
				ids = append(ids, it.ID)
			}
			sort.Strings(ids)
			return nil, errs.New(errs.Validation, "%q matches %d items", ref, len(found)).
				With("matches", strings.Join(ids, ", ")).Hint("use more characters of the id")
		}
	}
	return nil, errs.New(errs.Validation, "no library item %q", ref).
		With("root", l.Root).
		Hint("pass an item id (12 hex characters, or a unique prefix of at least 4), or the media file's path").
		Hint("`mediagen lib search` lists items with their ids; files without a sidecar need `mediagen lib add` first")
}

func isHex(s string) bool {
	for _, c := range s {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

func writeAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return errs.Wrap(errs.IO, err, "could not create a folder").With("path", filepath.Dir(path))
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not write a file").With("path", path)
	}
	_, werr := io.Copy(tmp, bytes.NewReader(data))
	cerr := tmp.Close()
	if werr == nil {
		werr = cerr
	}
	if werr == nil {
		if st, err := os.Stat(path); err == nil {
			_ = os.Chmod(tmp.Name(), st.Mode().Perm())
		} else {
			_ = os.Chmod(tmp.Name(), 0o644)
		}
		werr = os.Rename(tmp.Name(), path)
	}
	if werr != nil {
		os.Remove(tmp.Name())
		return errs.Wrap(errs.IO, werr, "could not write a file").With("path", path).
			Hint("check the folder is writable and the disk is not full")
	}
	return nil
}

// duplicateOf returns the id of the item a file is an exact copy of, or "".
func (l *Library) duplicateOf(path string) string {
	rel, err := filepath.Rel(l.Root, path)
	if err != nil {
		return ""
	}
	for id, paths := range l.Duplicates {
		for _, p := range paths {
			if p == rel {
				return id
			}
		}
	}
	return ""
}
