package library

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// Encoder settings, from the config file or the environment.
type Encoder struct {
	FFmpeg      string `json:"ffmpeg"`
	OpusBitrate string `json:"opus_bitrate"`
	WebPQuality int    `json:"webp_quality"`
}

// EncoderFromConfig reads library.export.* settings.
func EncoderFromConfig() Encoder {
	e := Encoder{FFmpeg: "ffmpeg", OpusBitrate: "48k", WebPQuality: 90}
	if v := config.Raw("MEDIAGEN_FFMPEG"); v != "" {
		e.FFmpeg = config.ExpandHome(v)
	}
	if v := config.Raw("MEDIAGEN_OPUS_BITRATE"); v != "" {
		e.OpusBitrate = v
	}
	if v := config.Raw("MEDIAGEN_WEBP_QUALITY"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 100 {
			e.WebPQuality = n
		}
	}
	return e
}

// FindFFmpeg returns the ffmpeg path, or an error that says how to get it.
func (e Encoder) FindFFmpeg() (string, error) {
	p, err := exec.LookPath(e.FFmpeg)
	if err != nil {
		return "", errs.New(errs.Config, "ffmpeg was not found, and exporting needs it to encode Opus and WebP").
			With("looked_for", e.FFmpeg).
			Hint("install it (macOS: brew install ffmpeg; Debian/Ubuntu: apt install ffmpeg)").
			Hint("or point library.export.ffmpeg in the config file (or $MEDIAGEN_FFMPEG) at the binary").
			Hint("or export with format \"keep\" to copy files without encoding")
	}
	return p, nil
}

// Formats an export can produce.
var Formats = []string{"auto", "keep"}

// ExportOptions control an export.
type ExportOptions struct {
	Dir    string // the game folder that holds (or will hold) manifest.json
	Pool   string // add the files to this pool
	Name   string // file name stem, for a single item
	Format string // auto (Opus for audio, WebP for images) or keep
	Game   string // game name; default: the git checkout's folder name
	DryRun bool
	// Replaces, for a single item, takes over this item's manifest entry
	// (same file name), so the game gets the new take in place of the old.
	Replaces *Item
}

// ExportedFile is one file an export wrote (or would write).
type ExportedFile struct {
	ID      string `json:"id"`
	File    string `json:"file"`
	Path    string `json:"path"`
	Action  string `json:"action"`  // added, updated
	Encoded string `json:"encoded"` // opus, webp, copied
	Bytes   int64  `json:"bytes,omitempty"`
}

// ExportReport says what an export did.
type ExportReport struct {
	Manifest string         `json:"manifest"`
	Game     string         `json:"game"`
	Pool     string         `json:"pool,omitempty"`
	DryRun   bool           `json:"dry_run,omitempty"`
	Files    []ExportedFile `json:"files"`
}

var stampPrefix = regexp.MustCompile(`^\d{8}-\d{6}-`)

// stemFor picks a file name stem: the title, else the original name without
// mediagen's timestamp prefix.
func stemFor(it *Item) string {
	if it.Meta.Title != "" {
		if s := slugify(it.Meta.Title); s != "" {
			return s
		}
	}
	base := strings.TrimSuffix(filepath.Base(it.Path), filepath.Ext(it.Path))
	if s := stampPrefix.ReplaceAllString(base, ""); s != "" {
		return s
	}
	return base
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slugify(s string) string {
	s = strings.Trim(nonSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 60 {
		s = strings.TrimRight(s[:60], "-")
	}
	return s
}

// Export copies items into a game folder, encoding them for shipping, and
// adds or updates their entries in the folder's manifest.json. An item that
// is already in the manifest keeps its file name, so re-exporting replaces
// the shipped file in place.
func (l *Library) Export(ctx context.Context, refs []string, o ExportOptions, enc Encoder) (*ExportReport, error) {
	if len(refs) == 0 {
		return nil, errs.New(errs.Usage, "nothing to export").Hint("pass one or more item ids")
	}
	if o.Name != "" && len(refs) > 1 {
		return nil, errs.New(errs.Usage, "a file name can only be given for one item").Hint("leave the name out; each file is named after its title or original name")
	}
	if o.Format == "" {
		o.Format = "auto"
	}
	if o.Format != "auto" && o.Format != "keep" {
		return nil, errs.New(errs.Validation, "unknown format %q", o.Format).With("formats", "auto (Opus for audio, WebP for images), keep (copy as is)")
	}
	dir, err := filepath.Abs(config.ExpandHome(o.Dir))
	if err != nil {
		return nil, errs.Wrap(errs.IO, err, "bad folder").With("dir", o.Dir)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		return nil, errs.New(errs.IO, "the target folder does not exist").With("dir", dir).
			Hint("create it first; export writes files and manifest.json into an existing folder of the game")
	}
	if rel, err := filepath.Rel(l.Root, dir); err == nil && !strings.HasPrefix(rel, "..") {
		return nil, errs.New(errs.Validation, "the target folder is inside the library").With("dir", dir).With("library", l.Root).
			Hint("export into a game's folder, e.g. ~/Documents/workspace/exultimate/assets/sfx")
	}
	items := make([]*Item, 0, len(refs))
	for _, r := range refs {
		it, err := l.Get(r)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	ffmpeg := ""
	if o.Format == "auto" {
		for _, it := range items {
			if needsEncoding(it) {
				if ffmpeg, err = enc.FindFFmpeg(); err != nil {
					return nil, err
				}
				break
			}
		}
	}
	mpath := filepath.Join(dir, "manifest.json")
	m, err := ReadManifest(mpath, true)
	if err != nil {
		return nil, err
	}
	game, rel := GameOf(mpath)
	if o.Game != "" {
		game = o.Game
	}
	rep := &ExportReport{Manifest: mpath, Game: game, Pool: o.Pool, DryRun: o.DryRun}
	taken := map[string]bool{}
	for _, it := range items {
		ext, how := targetExt(it, o.Format)
		clip := m.Clip(it.ID, it.SHA256, "")
		action := "updated"
		if o.Replaces != nil {
			if c := m.Clip(o.Replaces.ID, o.Replaces.SHA256, ""); c != nil {
				clip, action = c, "replaced"
			}
		}
		var file string
		if clip != nil {
			file = clip.str("file")
			if filepath.Ext(file) != ext {
				file = strings.TrimSuffix(file, filepath.Ext(file)) + ext
			}
		} else {
			action = "added"
			stem := o.Name
			if stem == "" {
				stem = stemFor(it)
			}
			file = stem + ext
			for i := 2; taken[file] || m.Clip("", "", file) != nil || exists(filepath.Join(dir, file)); i++ {
				file = stem + "-" + strconv.Itoa(i) + ext
			}
		}
		taken[file] = true
		out := filepath.Join(dir, file)
		ef := ExportedFile{ID: it.ID, File: file, Path: out, Action: action, Encoded: how}
		if action != "replaced" && clip != nil && clip.str("raw_sha256") == it.SHA256 && clip.str("file") == file {
			if sum, err := hashFile(out); err == nil && sum == clip.str("sha256") {
				// already shipped from this take: don't re-encode (encoders aren't byte-stable)
				ef.Action, ef.Encoded = "unchanged", "kept"
				if o.Pool != "" {
					m.AddToPool(o.Pool, file)
				}
				if !o.DryRun {
					if err := l.addUse(it, Use{Game: game, Manifest: rel, File: file, Path: mpath}); err != nil {
						return nil, err
					}
				}
				rep.Files = append(rep.Files, ef)
				continue
			}
		}
		if o.DryRun {
			rep.Files = append(rep.Files, ef)
			continue
		}
		if err := encode(ctx, ffmpeg, enc, it, out, how); err != nil {
			return nil, err
		}
		sum, err := hashFile(out)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(out); err == nil {
			ef.Bytes = st.Size()
		}
		if clip == nil {
			clip = newSidecar(mpath)
			m.Clips = append(m.Clips, clip)
		}
		old := clip.str("file")
		clip.set("file", file)
		clip.set("id", it.ID)
		clip.set("sha256", sum)
		if it.Meta.Title != "" {
			clip.set("title", it.Meta.Title)
		}
		clip.set("kind", it.Kind)
		if it.Prompt != "" && it.Prompt != m.Default("prompt") {
			clip.set("prompt", it.Prompt)
		}
		if it.Model != "" && it.Model != m.Default("model") {
			clip.set("model", it.Model)
		}
		if it.Tool != "" {
			clip.set("tool", it.Tool)
		}
		if it.Seconds > 0 {
			clip.set("seconds", it.Seconds)
		}
		if it.Width > 0 {
			clip.set("width", it.Width)
			clip.set("height", it.Height)
		}
		clip.set("raw", "raw/"+filepath.Base(it.Path))
		clip.set("raw_sha256", it.SHA256)
		if old != "" && old != file {
			_ = os.Remove(filepath.Join(dir, old))
			for name, files := range m.Pools {
				for i, f := range files {
					if f == old {
						m.Pools[name][i] = file
					}
				}
			}
		}
		if o.Pool != "" {
			m.AddToPool(o.Pool, file)
		}
		if err := l.addUse(it, Use{Game: game, Manifest: rel, File: file, Path: mpath}); err != nil {
			return nil, err
		}
		if action == "replaced" {
			if prev, err := l.Get(o.Replaces.ID); err == nil {
				if err := l.dropUse(prev, mpath, firstNonEmpty(old, file)); err != nil {
					return nil, err
				}
			}
		}
		rep.Files = append(rep.Files, ef)
	}
	if !o.DryRun {
		if err := m.Write(); err != nil {
			return nil, err
		}
	}
	return rep, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func needsEncoding(it *Item) bool {
	_, how := targetExt(it, "auto")
	return how != "copied"
}

// targetExt is the shipped file's extension and how it is made.
func targetExt(it *Item, format string) (ext, how string) {
	orig := strings.ToLower(filepath.Ext(it.Path))
	if format == "keep" {
		return orig, "copied"
	}
	switch {
	case strings.HasPrefix(it.MIMEType, "image/"):
		if orig == ".webp" {
			return orig, "copied"
		}
		return ".webp", "webp"
	case strings.HasPrefix(it.MIMEType, "audio/"):
		if orig == ".opus" {
			return orig, "copied"
		}
		return ".opus", "opus"
	}
	return orig, "copied"
}

func encode(ctx context.Context, ffmpeg string, enc Encoder, it *Item, out, how string) error {
	tmp := out + ".part" + filepath.Ext(out)
	defer os.Remove(tmp)
	var args []string
	switch how {
	case "copied":
		os.Remove(tmp)
		if err := copyFile(it.Path, tmp); err != nil {
			return err
		}
		return rename(tmp, out)
	case "opus":
		args = []string{"-hide_banner", "-loglevel", "error", "-y", "-i", it.Path, "-vn", "-map_metadata", "-1",
			"-c:a", "libopus", "-b:a", enc.OpusBitrate, "-f", "ogg", tmp}
	case "webp":
		args = []string{"-hide_banner", "-loglevel", "error", "-y", "-i", it.Path, "-map_metadata", "-1",
			"-c:v", "libwebp", "-quality", strconv.Itoa(enc.WebPQuality), "-f", "webp", tmp}
	}
	cmd := exec.CommandContext(ctx, ffmpeg, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errs.Wrap(errs.IO, err, "ffmpeg could not encode %s", filepath.Base(it.Path)).
			With("command", ffmpeg+" "+strings.Join(args, " ")).
			With("ffmpeg_said", strings.TrimSpace(stderr.String())).
			Hint("run the command above by hand to see the whole error").
			Hint("ffmpeg needs libopus (audio) and libwebp (images): `ffmpeg -encoders | grep -E 'libopus|libwebp'`")
	}
	return rename(tmp, out)
}

func rename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return errs.Wrap(errs.IO, err, "could not write the exported file").With("path", to)
	}
	return nil
}

// PackReport says what a pack did.
type PackReport struct {
	Manifest string   `json:"manifest"`
	Zip      string   `json:"zip"`
	SHA256   string   `json:"sha256"`
	Bytes    int64    `json:"bytes"`
	Release  string   `json:"release"`
	Repo     string   `json:"repo,omitempty"`
	Files    int      `json:"files"`
	Missing  []string `json:"missing,omitempty"`
	Upload   string   `json:"upload_command,omitempty"`
}

var releaseRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// Pack zips the raw takes behind a manifest's clips (and a copy of the
// manifest) for a release, and records the zip in the manifest's "source".
// It uploads nothing: the report carries the command that does.
func (l *Library) Pack(manifest, release, repo, outDir string) (*PackReport, error) {
	if !releaseRE.MatchString(release) {
		return nil, errs.New(errs.Validation, "bad release name %q", release).
			Hint("letters, digits, . _ -; e.g. exultimate-ambience-r2 (game, set, revision)")
	}
	m, err := ReadManifest(manifest, false)
	if err != nil {
		return nil, err
	}
	if outDir == "" {
		outDir = filepath.Join(l.Root, "releases")
	}
	outDir = config.ExpandHome(outDir)
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not create the output folder").With("path", outDir)
	}
	byHash := map[string]*Item{}
	for _, it := range l.items {
		byHash[it.SHA256] = it
	}
	zpath := filepath.Join(outDir, release+".zip")
	rep := &PackReport{Manifest: m.Path, Zip: zpath, Release: release, Repo: repo}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	used := map[string]bool{"manifest.json": true}
	for _, c := range m.Clips {
		it, ok := l.items[c.str("id")]
		if !ok {
			it, ok = byHash[c.str("raw_sha256")]
		}
		if !ok {
			rep.Missing = append(rep.Missing, c.str("file"))
			continue
		}
		name := c.str("raw")
		if name == "" || strings.Contains(name, "..") || filepath.IsAbs(name) {
			name = "raw/" + filepath.Base(it.Path)
		}
		if used[name] {
			name = "raw/" + it.ID + "-" + filepath.Base(it.Path)
		}
		used[name] = true
		if c.str("raw") != name {
			c.set("raw", name)
		}
		if err := addToZip(zw, name, it.Path); err != nil {
			return nil, err
		}
		rep.Files++
	}
	if rep.Files == 0 {
		return nil, errs.New(errs.Validation, "none of the manifest's raw takes are in the library").With("manifest", m.Path).
			Hint("run `mediagen lib import` on the manifest first, or export the items with `mediagen lib export`")
	}
	if err := addToZip(zw, "manifest.json", m.Path); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, errs.Wrap(errs.IO, err, "could not build the zip")
	}
	if err := writeAtomic(zpath, buf.Bytes()); err != nil {
		return nil, err
	}
	sum := sha256.Sum256(buf.Bytes())
	rep.SHA256, rep.Bytes = hex.EncodeToString(sum[:]), int64(buf.Len())
	src := map[string]any{"release": release, "file": filepath.Base(zpath), "sha256": rep.SHA256}
	if repo != "" {
		src["repo"] = repo
	}
	m.obj.set("source", src)
	if err := m.Write(); err != nil {
		return nil, err
	}
	r := repo
	if r == "" {
		r = "OWNER/REPO"
	}
	rep.Upload = "gh release create " + release + " " + shellQuote(zpath) + " --repo " + r + " --title " + release + " --notes " + shellQuote("Raw takes for "+gameDir(m.Path))
	return rep, nil
}

func addToZip(zw *zip.Writer, name, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not read a file for the zip").With("path", path)
	}
	defer f.Close()
	w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Store})
	if err != nil {
		return errs.Wrap(errs.IO, err, "could not add to the zip").With("name", name)
	}
	if _, err := io.Copy(w, f); err != nil {
		return errs.Wrap(errs.IO, err, "could not add to the zip").With("name", name)
	}
	return nil
}

func shellQuote(s string) string {
	if s != "" && !strings.ContainsAny(s, " '\"$`\\!*?;&|<>()") {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func gameDir(manifest string) string {
	g, rel := GameOf(manifest)
	return g + " " + filepath.ToSlash(filepath.Dir(rel))
}
