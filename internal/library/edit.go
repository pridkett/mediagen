package library

import (
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pridkett/mediagen/internal/errs"
)

// Patch changes an item's library block. Nil fields are left alone.
type Patch struct {
	Title      *string  `json:"title,omitempty"`
	Kind       *string  `json:"kind,omitempty"`
	Status     *string  `json:"status,omitempty"`
	Rating     *int     `json:"rating,omitempty"`
	Start      *float64 `json:"start,omitempty"`
	End        *float64 `json:"end,omitempty"`
	LoopMatch  *float64 `json:"-"` // set with Start and End when mediagen found them
	Notes      *string  `json:"notes,omitempty"`
	Source     *string  `json:"source,omitempty"`
	Group      *string  `json:"group,omitempty"`
	Tags       []string `json:"tags,omitempty"` // replaces all tags when SetTags is true
	SetTags    bool     `json:"-"`
	AddTags    []string `json:"add_tags,omitempty"`
	RemoveTags []string `json:"remove_tags,omitempty"`
}

var tagRE = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._:/+-]{0,63}$`)

// CheckTag validates one tag.
func CheckTag(t string) error {
	if !tagRE.MatchString(t) {
		return errs.New(errs.Validation, "bad tag %q", t).
			Hint("tags are 1-64 characters: letters, digits, space and . _ : / + -, starting with a letter or digit").
			Hint("use key:value for facets, e.g. region:forest, game:realms, mood:tense")
	}
	return nil
}

// Validate checks a patch before anything is written.
func (p *Patch) Validate() error {
	if p.Kind != nil && !slices.Contains(Kinds, *p.Kind) {
		return errs.New(errs.Validation, "unknown kind %q", *p.Kind).With("kinds", strings.Join(Kinds, ", "))
	}
	if p.Status != nil && !slices.Contains(Statuses, *p.Status) {
		return errs.New(errs.Validation, "unknown status %q", *p.Status).With("statuses", strings.Join(Statuses, ", ")).
			Hint("candidate = new, not judged yet; keep = good; reject = hidden from searches; replaced = superseded by a better take")
	}
	if p.Rating != nil && (*p.Rating < 0 || *p.Rating > 5) {
		return errs.New(errs.Validation, "rating must be 0 to 5, got %d", *p.Rating).Hint("0 clears the rating")
	}
	if p.Start != nil && *p.Start < 0 {
		return errs.New(errs.Validation, "start must be 0 or more seconds, got %g", *p.Start)
	}
	if p.End != nil && *p.End < 0 {
		return errs.New(errs.Validation, "end must be 0 or more seconds, got %g", *p.End).Hint("0 clears it")
	}
	for _, list := range [][]string{p.Tags, p.AddTags, p.RemoveTags} {
		for _, t := range list {
			if err := CheckTag(t); err != nil {
				return err
			}
		}
	}
	return nil
}

// Update applies a patch to an item and writes its sidecar.
func (l *Library) Update(ref string, p Patch) (*Item, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	it, err := l.Get(ref)
	if err != nil {
		return nil, err
	}
	m := it.Meta
	if p.Title != nil {
		m.Title = *p.Title
	}
	if p.Kind != nil {
		m.Kind = *p.Kind
	}
	if p.Status != nil {
		m.Status = *p.Status
	}
	if p.Rating != nil {
		m.Rating = *p.Rating
	}
	if p.Start != nil {
		m.Start = math.Round(*p.Start*1000) / 1000
	}
	if p.End != nil {
		m.End = math.Round(*p.End*1000) / 1000
	}
	if p.Start != nil || p.End != nil {
		m.LoopMatch = 0
		if p.LoopMatch != nil {
			m.LoopMatch = *p.LoopMatch
		}
		if m.End > 0 && m.End <= m.Start {
			return nil, errs.New(errs.Validation, "the loop would end at %g s, before it starts at %g s", m.End, m.Start).
				Hint("end 0 clears the end")
		}
	}
	if p.Notes != nil {
		m.Notes = *p.Notes
	}
	if p.Source != nil {
		m.Source = *p.Source
	}
	if p.Group != nil {
		m.Group = *p.Group
	}
	if p.SetTags {
		m.Tags = nil
		m.Tags = addTags(m.Tags, p.Tags)
	}
	m.Tags = addTags(m.Tags, p.AddTags)
	for _, t := range p.RemoveTags {
		m.Tags = slices.DeleteFunc(m.Tags, func(x string) bool { return strings.EqualFold(x, t) })
	}
	if err := l.writeMeta(it, m); err != nil {
		return nil, err
	}
	return it, nil
}

func addTags(tags, add []string) []string {
	for _, t := range add {
		t = strings.TrimSpace(t)
		if t != "" && !hasTag(tags, t) {
			tags = append(tags, t)
		}
	}
	return tags
}

// writeMeta stores m as the item's library block and refreshes the item.
func (l *Library) writeMeta(it *Item, m Meta) error {
	sc, err := readSidecar(it.Sidecar)
	if err != nil {
		return err
	}
	m.ID = it.ID
	if m.Kind == "" {
		m.Kind = it.Kind
	}
	sc.set("library", m)
	if err := sc.write(); err != nil {
		return err
	}
	fill(it, sc)
	l.touch(it)
	return nil
}

// touch refreshes an item's cache entry after its sidecar changed.
func (l *Library) touch(it *Item) {
	info, err1 := os.Stat(it.Path)
	sst, err2 := os.Stat(it.Sidecar)
	if err1 != nil || err2 != nil {
		return
	}
	l.items[it.ID] = it
	l.cache[it.RelPath] = cacheEntry{Size: info.Size(), ModTime: info.ModTime(), SidecarTime: sst.ModTime(), Item: it}
	_ = l.saveIndex()
}

// AddOptions describe a file mediagen didn't make.
type AddOptions struct {
	Prompt string
	Kind   string
	Title  string
	Tags   []string
	Source string // where it came from: chatgpt, suno, hand-made...
	Model  string
	Notes  string
	Subdir string // where to copy it when it is outside the root (default "imported")
	Move   bool   // move instead of copy
}

// Add brings a file into the library: it is copied (or moved) under the
// root when it lives elsewhere, and a sidecar is written next to it.
func (l *Library) Add(src string, o AddOptions) (*Item, bool, error) {
	abs, err := filepath.Abs(src)
	if err != nil {
		return nil, false, errs.Wrap(errs.IO, err, "bad path").With("path", src)
	}
	st, err := os.Stat(abs)
	if err != nil || st.IsDir() {
		return nil, false, errs.New(errs.IO, "no such file").With("path", abs).Hint("pass the path of an image or audio file")
	}
	if MediaType(abs) == "" {
		return nil, false, errs.New(errs.Validation, "not a media file mediagen knows").With("path", abs).
			With("extensions", strings.Join(knownExts(), " "))
	}
	if o.Kind != "" && !slices.Contains(Kinds, o.Kind) {
		return nil, false, errs.New(errs.Validation, "unknown kind %q", o.Kind).With("kinds", strings.Join(Kinds, ", "))
	}
	if o.Kind == "" {
		if strings.HasPrefix(MediaType(abs), "image/") {
			o.Kind = "image"
		} else {
			return nil, false, errs.New(errs.Validation, "say what kind of audio this is").With("path", abs).
				Hint("pass kind: music, sfx or speech (CLI: --kind sfx)")
		}
	}
	for _, t := range o.Tags {
		if err := CheckTag(t); err != nil {
			return nil, false, err
		}
	}
	dst := abs
	copied := false
	if rel, err := filepath.Rel(l.Root, abs); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		sub := o.Subdir
		if sub == "" {
			sub = "imported"
		}
		clean := filepath.Clean(sub)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return nil, false, errs.New(errs.Validation, "subdir must stay inside the library").With("subdir", sub)
		}
		dir := filepath.Join(l.Root, clean)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, false, errs.Wrap(errs.IO, err, "could not create a folder").With("path", dir)
		}
		dst, err = freeName(dir, filepath.Base(abs))
		if err != nil {
			return nil, false, err
		}
		if err := copyFile(abs, dst); err != nil {
			return nil, false, err
		}
		if o.Move {
			_ = os.Remove(abs)
		}
		copied = true
	}
	side := sidecarFor(dst)
	if other, err := readSidecar(side); err == nil {
		if f := other.str("file"); f != "" && f != filepath.Base(dst) {
			return nil, false, errs.New(errs.Validation, "%s already belongs to %s", filepath.Base(side), f).
				With("sidecar", side).
				Hint("a sidecar sits next to its file with the same name stem, so two files can't share one stem").
				Hint("rename this file (or copy it elsewhere and add that copy)")
		}
		return nil, false, errs.New(errs.Validation, "this file already has a sidecar").With("sidecar", side).
			Hint("it is already in the library: `mediagen lib show %s`; change it with `mediagen lib set`", dst)
	}
	sc := newSidecar(side)
	sc.set("file", filepath.Base(dst))
	sc.set("created", time.Now().Format(time.RFC3339))
	if o.Prompt != "" {
		sc.set("prompt", o.Prompt)
	}
	if o.Model != "" {
		sc.set("model", o.Model)
	}
	sc.set("library", Meta{Kind: o.Kind, Title: o.Title, Tags: addTags(nil, o.Tags), Source: o.Source, Notes: o.Notes, Status: "candidate"})
	if err := sc.write(); err != nil {
		return nil, false, err
	}
	if _, err := l.Scan(); err != nil {
		return nil, false, err
	}
	it, err := l.Get(dst)
	if err != nil {
		return nil, false, err
	}
	// record the id now that the hash is known
	m := it.Meta
	if err := l.writeMeta(it, m); err != nil {
		return nil, false, err
	}
	return it, copied, nil
}

func knownExts() []string {
	var out []string
	for e := range mediaTypes {
		out = append(out, e)
	}
	slices.Sort(out)
	return out
}

func freeName(dir, base string) (string, error) {
	ext := filepath.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for i := 0; i < 1000; i++ {
		name := stem
		if i > 0 {
			name = stem + "_" + strconv.Itoa(i)
		}
		p := filepath.Join(dir, name+ext)
		_, err1 := os.Stat(p)
		_, err2 := os.Stat(filepath.Join(dir, name+".json"))
		if errors.Is(err1, fs.ErrNotExist) && errors.Is(err2, fs.ErrNotExist) {
			return p, nil
		}
	}
	return "", errs.New(errs.IO, "could not find a free file name").With("dir", dir).With("name", base)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not read the file").With("path", src)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not create the copy").With("path", dst)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return errs.Wrap(errs.IO, err, "could not copy the file").With("from", src).With("to", dst)
	}
	return out.Close()
}
