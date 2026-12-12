package tool

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	_ "image/gif" // register decoders for previews
	_ "image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"

	"github.com/pridkett/mediagen/internal/diag"
)

// PreviewMax is the longest side of an image preview, in pixels.
const PreviewMax = 512

// Save writes data under the output directory and a sidecar JSON next to it.
// stem may be empty; a timestamp plus a slug of hint is used then. index > 0
// appends "-<index>" for multi-output calls.
func (env *Env) Save(args Args, hint, ext string, index int, data []byte, mime string, sidecar map[string]any) (File, error) {
	dir := env.Config.OutputDir
	if sub := args.String("output_subdir"); sub != "" {
		clean := filepath.Clean(sub)
		if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, "../") {
			return File{}, errors.New("output_subdir must stay inside the output directory")
		}
		dir = filepath.Join(dir, clean)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return File{}, writeError(dir, err)
	}
	stem := args.String("output_name")
	if stem == "" {
		stem = time.Now().Format("20060102-150405")
		if s := slug(hint); s != "" {
			stem += "-" + s
		}
	}
	if index > 0 {
		stem = fmt.Sprintf("%s-%d", stem, index)
	}
	path, f, err := createUnique(dir, stem, ext)
	if err != nil {
		return File{}, writeError(dir, err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return File{}, writeError(dir, err)
	}
	if err := f.Close(); err != nil {
		return File{}, writeError(dir, err)
	}
	out := File{Path: path, MIMEType: mime, Bytes: len(data)}
	if sidecar != nil {
		sc := strings.TrimSuffix(path, ext) + ".json"
		sidecar["file"] = filepath.Base(path)
		sidecar["created"] = time.Now().Format(time.RFC3339)
		b, _ := json.MarshalIndent(sidecar, "", "  ")
		if err := os.WriteFile(sc, append(b, '\n'), 0o644); err == nil {
			out.Sidecar = sc
		}
	}
	if strings.HasPrefix(mime, "image/") && mime != "image/svg+xml" {
		out.Preview = Preview(data)
	}
	return out, nil
}

// writeError explains a result that could not be saved.
func writeError(dir string, err error) error {
	return &diag.Error{Code: "cannot_write_output", Message: "the server answered, but the result could not be saved: " + err.Error(),
		Details: map[string]any{"directory": dir},
		Causes:  []string{"The output directory isn't writable, a file has its name, or the disk is full."},
		Fixes: []string{"Choose another directory: --out DIR, or export MEDIAGEN_OUTPUT_DIR=DIR", "Run `mediagen doctor`, which tests that the directory is writable.",
			"The generation itself was made and billed; running it again makes a new one."},
		Help: "mediagen help output", Exit: diag.ExitFailure, Err: err}
}

func createUnique(dir, stem, ext string) (string, *os.File, error) {
	for i := 0; i < 1000; i++ {
		name := stem
		if i > 0 {
			name = fmt.Sprintf("%s_%d", stem, i)
		}
		p := filepath.Join(dir, name+ext)
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			return p, f, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return "", nil, err
		}
	}
	return "", nil, fmt.Errorf("could not find a free file name for %s%s in %s", stem, ext, dir)
}

var nonSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = nonSlug.ReplaceAllString(strings.ToLower(s), "-")
	s = strings.Trim(s, "-")
	if len(s) > 40 {
		s = strings.TrimRight(s[:40], "-")
	}
	return s
}

// Preview returns a JPEG no larger than PreviewMax on its longest side, or
// nil if the image can't be decoded. Transparent areas become white.
func Preview(data []byte) []byte {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w == 0 || h == 0 {
		return nil
	}
	scale := 1.0
	if m := max(w, h); m > PreviewMax {
		scale = float64(PreviewMax) / float64(m)
	}
	dw, dh := max(1, int(float64(w)*scale)), max(1, int(float64(h)*scale))
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, b, draw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80}); err != nil {
		return nil
	}
	return buf.Bytes()
}

// ExtForMIME maps a content type to a file extension.
func ExtForMIME(mime string) string {
	mime = strings.ToLower(strings.TrimSpace(strings.SplitN(mime, ";", 2)[0]))
	switch mime {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "image/svg+xml":
		return ".svg"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/ogg", "audio/opus":
		return ".opus"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/basic":
		return ".ulaw"
	case "audio/pcm", "audio/l16":
		return ".pcm"
	}
	return ".bin"
}
