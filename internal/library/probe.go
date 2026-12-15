package library

import (
	"bytes"
	"encoding/binary"
	"image"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	_ "image/gif" // decoders for image sizes
	_ "image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// Probe is what can be read from a media file without decoding it.
type Probe struct {
	MIMEType string  `json:"mime_type"`
	Width    int     `json:"width,omitempty"`
	Height   int     `json:"height,omitempty"`
	Seconds  float64 `json:"seconds,omitempty"`
}

// mediaTypes maps extensions to MIME types. Only these files can be items.
var mediaTypes = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".opus": "audio/ogg",
	".oga":  "audio/ogg",
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
}

// MediaType returns the MIME type for a path's extension, or "".
func MediaType(path string) string {
	return mediaTypes[strings.ToLower(filepath.Ext(path))]
}

// ProbeFile reads a file's dimensions or length. Unknown details stay zero;
// probing never fails a scan.
func ProbeFile(path string) Probe {
	p := Probe{MIMEType: MediaType(path)}
	f, err := os.Open(path)
	if err != nil {
		return p
	}
	defer f.Close()
	switch {
	case strings.HasPrefix(p.MIMEType, "image/"):
		if c, _, err := image.DecodeConfig(f); err == nil {
			p.Width, p.Height = c.Width, c.Height
		}
	case p.MIMEType == "audio/wav":
		p.Seconds = wavSeconds(f)
	case p.MIMEType == "audio/mpeg":
		p.Seconds = mp3Seconds(f)
	case p.MIMEType == "audio/ogg":
		p.Seconds = oggSeconds(f)
	}
	if p.Seconds > 0 {
		p.Seconds = math.Round(p.Seconds*100) / 100
	}
	return p
}

// wavSeconds reads the RIFF fmt and data chunk sizes.
func wavSeconds(r io.ReadSeeker) float64 {
	var hdr [12]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil || string(hdr[0:4]) != "RIFF" || string(hdr[8:12]) != "WAVE" {
		return 0
	}
	var byteRate uint32
	for {
		var ch [8]byte
		if _, err := io.ReadFull(r, ch[:]); err != nil {
			return 0
		}
		id, size := string(ch[0:4]), binary.LittleEndian.Uint32(ch[4:8])
		switch id {
		case "fmt ":
			buf := make([]byte, size)
			if _, err := io.ReadFull(r, buf); err != nil || len(buf) < 12 {
				return 0
			}
			byteRate = binary.LittleEndian.Uint32(buf[8:12])
			if size%2 == 1 {
				r.Seek(1, io.SeekCurrent)
			}
		case "data":
			if byteRate == 0 {
				return 0
			}
			return float64(size) / float64(byteRate)
		default:
			if _, err := r.Seek(int64(size+size%2), io.SeekCurrent); err != nil {
				return 0
			}
		}
	}
}

var (
	mp3Bitrates = [2][16]int{ // kbps, layer III: [MPEG1, MPEG2/2.5]
		{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0},
		{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0},
	}
	mp3Rates = [3][3]int{ // [version][index]: MPEG1, MPEG2, MPEG2.5
		{44100, 48000, 32000},
		{22050, 24000, 16000},
		{11025, 12000, 8000},
	}
)

// mp3Seconds uses the Xing/Info frame count when present, else assumes a
// constant bitrate from the first frame (what ElevenLabs returns).
func mp3Seconds(f *os.File) float64 {
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	head := make([]byte, 64*1024)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	off := 0
	if len(head) >= 10 && string(head[0:3]) == "ID3" {
		size := int(head[6]&0x7f)<<21 | int(head[7]&0x7f)<<14 | int(head[8]&0x7f)<<7 | int(head[9]&0x7f)
		off = 10 + size
		if head[5]&0x10 != 0 {
			off += 10
		}
	}
	for ; off+4 <= len(head); off++ {
		if head[off] != 0xff || head[off+1]&0xe0 != 0xe0 {
			continue
		}
		h := head[off : off+4]
		ver := (h[1] >> 3) & 3 // 3 = MPEG1, 2 = MPEG2, 0 = MPEG2.5
		layer := (h[1] >> 1) & 3
		bi, ri := h[2]>>4, (h[2]>>2)&3
		if ver == 1 || layer != 1 || bi == 0 || bi == 15 || ri == 3 {
			continue // only layer III frames
		}
		vi, bv := 0, 0
		switch ver {
		case 2:
			vi, bv = 1, 1
		case 0:
			vi, bv = 2, 1
		}
		rate := mp3Rates[vi][ri]
		kbps := mp3Bitrates[bv][bi]
		samples := 1152
		if ver != 3 {
			samples = 576
		}
		mono := h[3]>>6 == 3
		side := 32
		switch {
		case ver == 3 && mono:
			side = 17
		case ver != 3 && !mono:
			side = 17
		case ver != 3 && mono:
			side = 9
		}
		x := off + 4 + side
		if x+12 <= len(head) {
			tag := string(head[x : x+4])
			if (tag == "Xing" || tag == "Info") && head[x+7]&1 != 0 {
				frames := binary.BigEndian.Uint32(head[x+8 : x+12])
				return float64(frames) * float64(samples) / float64(rate)
			}
		}
		audio := st.Size() - int64(off)
		return float64(audio) * 8 / float64(kbps*1000)
	}
	return 0
}

// oggSeconds reads the last page's granule position and the codec header's
// sample rate (Opus always counts at 48 kHz, after its pre-skip).
func oggSeconds(f *os.File) float64 {
	first := make([]byte, 512)
	n, _ := io.ReadFull(f, first)
	first = first[:n]
	var rate float64
	var preskip uint64
	switch {
	case bytes.Contains(first, []byte("OpusHead")):
		i := bytes.Index(first, []byte("OpusHead"))
		if i+12 <= len(first) {
			preskip = uint64(binary.LittleEndian.Uint16(first[i+10 : i+12]))
		}
		rate = 48000
	case bytes.Contains(first, []byte("\x01vorbis")):
		i := bytes.Index(first, []byte("\x01vorbis"))
		if i+16 <= len(first) {
			rate = float64(binary.LittleEndian.Uint32(first[i+12 : i+16]))
		}
	}
	if rate == 0 {
		return 0
	}
	st, err := f.Stat()
	if err != nil {
		return 0
	}
	tail := int64(64 * 1024)
	if tail > st.Size() {
		tail = st.Size()
	}
	buf := make([]byte, tail)
	if _, err := f.ReadAt(buf, st.Size()-tail); err != nil && err != io.EOF {
		return 0
	}
	i := bytes.LastIndex(buf, []byte("OggS"))
	if i < 0 || i+14 > len(buf) {
		return 0
	}
	g := binary.LittleEndian.Uint64(buf[i+6 : i+14])
	if g == math.MaxUint64 || g < preskip {
		return 0
	}
	return float64(g-preskip) / rate
}
