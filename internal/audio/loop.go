// Package audio analyses sound files.
package audio

import (
	"context"
	"encoding/binary"
	"math"
	"math/cmplx"
	"os/exec"
	"runtime"
	"sort"
	"sync"

	"github.com/pridkett/mediagen/internal/errs"
)

// Loop is a stretch of music that can repeat: playing from End on sounds
// like playing from Start on, so a player can jump from one to the other.
type Loop struct {
	Start float64 `json:"start"` // seconds
	End   float64 `json:"end"`
	// Match is how alike the music around the two points is, 0 to 1. The
	// join is compared with how much the piece normally changes: 1 is no
	// change at all, 0 is as different as two random moments.
	Match float64 `json:"match"`
}

const (
	loopRate   = 16000 // analysis sample rate
	hop        = 800   // 50 ms
	window     = 2048
	bands      = 24
	dims       = bands + 12
	before     = 30   // frames compared before the join: 1.5 s
	after      = 50   // and after it: 2.5 s
	minLoop    = 20.0 // seconds
	maxLoop    = 179.0
	shortCost  = 0.5  // of the piece's normal change, for a loop of no length
	levelCost  = 0.06 // per dB of difference in volume
	candidates = 12
)

// ErrNoLoop means the piece has no two places alike enough to join.
var ErrNoLoop = errs.New(errs.Validation, "no good place to loop was found")

// Decode reads a file as mono samples at 16 kHz.
func Decode(ctx context.Context, ffmpeg, path string) ([]float32, error) {
	out, err := exec.CommandContext(ctx, ffmpeg, "-v", "error", "-nostdin", "-i", path, "-f", "f32le", "-ac", "1", "-ar", "16000", "-").Output()
	if err != nil || len(out) == 0 {
		return nil, errs.Wrap(errs.IO, err, "ffmpeg could not decode the file").With("path", path)
	}
	pcm := make([]float32, len(out)/4)
	for i := range pcm {
		pcm[i] = math.Float32frombits(binary.LittleEndian.Uint32(out[i*4:]))
	}
	return pcm, nil
}

// FindLoop picks the best loop in mono 16 kHz samples. It describes every
// 50 ms by its loudness in each band and its notes, looks for two moments far
// apart whose surroundings match, then lines the waveforms up. A from of 0 or
// more fixes the start to within a quarter second of it; below 0 the start can
// be anywhere.
func FindLoop(pcm []float32, from float64) (Loop, error) {
	frames := describe(pcm)
	n := len(frames)
	first, last, shortest := 0, n, math.Max(minLoop, float64(len(pcm))/loopRate/3)
	if from >= 0 {
		at := int(from * loopRate / hop)
		first, last, shortest = max(0, at-5), at+5, minLoop
	}
	lo := int(shortest * loopRate / hop)
	hi := min(n-after-before, int(maxLoop*loopRate/hop))
	if hi <= lo {
		return Loop{}, ErrNoLoop
	}
	usual := usualChange(frames)
	loud := loudness(pcm)
	ref := median(loud)
	if ref < -60 {
		return Loop{}, ErrNoLoop // silence
	}

	// best start for each length
	type pick struct {
		start, lag int
		diff, cost float64
	}
	picks := make([]pick, hi-lo)
	var wg sync.WaitGroup
	work := make(chan int)
	for range runtime.NumCPU() {
		wg.Go(func() {
			for lag := range work {
				best := pick{cost: math.Inf(1)}
				m := n - lag
				d := make([]float64, m+1) // running sum
				for t := range m {
					d[t+1] = d[t] + distance(&frames[t], &frames[t+lag])
				}
				for s := first; s <= last && s+after < m; s++ {
					a := max(0, s-before)
					if from < 0 && (loud[s] < ref-9 || loud[s+lag] < ref-9) {
						continue // quiet places match each other, and make a hole
					}
					diff := (d[s+after] - d[a]) / float64(s+after-a) / usual
					cost := diff + shortCost*(1-float64(lag)/float64(n))
					if s < before {
						cost += 0.1 // an opening has nothing before it to compare
					}
					if cost < best.cost {
						cost += levelCost * levelGap(loud, s, s+lag)
					}
					if cost < best.cost {
						best = pick{s, lag, diff, cost}
					}
				}
				picks[lag-lo] = best
			}
		})
	}
	for lag := lo; lag < hi; lag++ {
		work <- lag
	}
	close(work)
	wg.Wait()

	sort.Slice(picks, func(i, j int) bool { return picks[i].cost < picks[j].cost })
	var tried []pick
	best, bestCost := Loop{}, math.Inf(1)
	for _, p := range picks {
		if len(tried) == candidates || math.IsInf(p.cost, 1) {
			break
		}
		near := false
		for _, q := range tried {
			near = near || abs(p.start-q.start) < 10 && abs(p.lag-q.lag) < 4
		}
		if near {
			continue
		}
		tried = append(tried, p)
		start := onset(pcm, p.start*hop)
		end, fit := align(pcm, start, start+p.lag*hop)
		if cost := p.cost - 0.15*fit; cost < bestCost {
			bestCost = cost
			best = Loop{Start: seconds(start), End: seconds(end), Match: math.Round(100*math.Max(0, 1-p.diff)) / 100}
		}
	}
	if len(tried) == 0 {
		return Loop{}, ErrNoLoop
	}
	return best, nil
}

func seconds(sample int) float64 { return math.Round(float64(sample)/loopRate*1000) / 1000 }

func abs(n int) int { return max(n, -n) }

type frame [dims]float32

// describe turns samples into one frame per hop: smoothed loudness in bands,
// in tens of dB, and how strong each of the twelve notes is.
func describe(pcm []float32) []frame {
	n := len(pcm) / hop
	out := make([]frame, n)
	hann := make([]float64, window)
	for i := range hann {
		hann[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/window)
	}
	bandOf, noteOf := make([]int, window/2), make([]int, window/2)
	mel := func(f float64) float64 { return math.Log1p(f / 700) }
	for k := range bandOf {
		f := float64(k) * loopRate / window
		bandOf[k], noteOf[k] = -1, -1
		if f >= 40 {
			bandOf[k] = min(bands-1, int(bands*(mel(f)-mel(40))/(mel(loopRate/2)-mel(40))))
		}
		if f >= 110 && f <= 2000 {
			noteOf[k] = ((int(math.Round(12*math.Log2(f/440))) % 12) + 12) % 12
		}
	}
	var wg sync.WaitGroup
	part := n/runtime.NumCPU() + 1
	for a := 0; a < n; a += part {
		wg.Go(func() {
			buf := make([]complex128, window)
			for t := a; t < min(n, a+part); t++ {
				for i := range buf {
					v := 0.0
					if j := t*hop + i - window/2; j >= 0 && j < len(pcm) {
						v = float64(pcm[j])
					}
					buf[i] = complex(v*hann[i], 0)
				}
				fft(buf)
				var band [bands]float64
				var note [12]float64
				for k := range bandOf {
					p := real(buf[k])*real(buf[k]) + imag(buf[k])*imag(buf[k])
					if b := bandOf[k]; b >= 0 {
						band[b] += p
					}
					if b := noteOf[k]; b >= 0 {
						note[b] += math.Sqrt(p)
					}
				}
				norm := 1e-9
				for _, v := range note {
					norm += v * v
				}
				norm = math.Sqrt(norm)
				for b, v := range band {
					out[t][b] = float32(math.Log10(v + 1e-4))
				}
				for b, v := range note {
					out[t][bands+b] = float32(v / norm)
				}
			}
		})
	}
	wg.Wait()
	return out
}

// distance weighs the notes as much as the loudness.
func distance(a, b *frame) float64 {
	var loud, notes float32
	for i := range bands {
		d := a[i] - b[i]
		loud += d * d
	}
	for i := bands; i < dims; i++ {
		d := a[i] - b[i]
		notes += d * d
	}
	return math.Sqrt(float64(loud)/bands) + math.Sqrt(float64(notes))
}

// usualChange is the typical distance between two moments of the piece.
func usualChange(f []frame) float64 {
	var all []float64
	for i := range 4000 {
		a, b := (i*7919)%len(f), (i*104729+len(f)/3)%len(f)
		if a != b {
			all = append(all, distance(&f[a], &f[b]))
		}
	}
	return math.Max(median(all), 1e-6)
}

// loudness is the level in dB over the second around each hop.
func loudness(pcm []float32) []float64 {
	n := len(pcm) / hop
	sum := make([]float64, n+1)
	for t := range n {
		e := 0.0
		for _, v := range pcm[t*hop : (t+1)*hop] {
			e += float64(v) * float64(v)
		}
		sum[t+1] = sum[t] + e
	}
	out := make([]float64, n)
	for t := range out {
		a, b := max(0, t-10), min(n, t+10)
		out[t] = 10 * math.Log10((sum[b]-sum[a])/float64((b-a)*hop)+1e-10)
	}
	return out
}

// levelGap is the biggest difference in volume between the two points, in dB,
// over the second before them and the two seconds after.
func levelGap(loud []float64, a, b int) float64 {
	gap := math.Abs(loud[a+10] - loud[b+10])
	gap = max(gap, math.Abs(loud[a+30]-loud[b+30]))
	if a >= 10 {
		gap = max(gap, math.Abs(loud[a-10]-loud[b-10]))
	}
	return gap
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	return s[len(s)/2]
}

// onset moves a start to where a note begins, if one does within 200 ms.
func onset(pcm []float32, at int) int {
	const step = 80 // 5 ms
	energy := func(i int) float64 {
		e := 1e-7
		for j := max(0, i); j < min(len(pcm), i+4*step); j++ {
			e += float64(pcm[j]) * float64(pcm[j])
		}
		return e
	}
	best, rise := at, 2.0 // 3 dB, or it is not a beginning
	for i := max(4*step, at-40*step); i <= at+40*step; i += step {
		if r := energy(i) / energy(i-4*step); r > rise {
			best, rise = i, r
		}
	}
	return best
}

// align moves an end by up to 60 ms so its waveform best lines up with the
// start's, and says how well they correlate (-1 to 1).
func align(pcm []float32, start, end int) (int, float64) {
	const reach, length = 960, 6400
	from := max(0, start-length/4)
	lead := start - from
	best, fit := end, math.Inf(-1)
	for e := end - reach; e <= end+reach; e += 2 {
		if e-lead < 0 || e-lead+length > len(pcm) || from+length > len(pcm) {
			continue
		}
		a, b := pcm[from:from+length], pcm[e-lead:e-lead+length]
		var ab, aa, bb float64
		for i := 0; i < length; i += 2 {
			x, y := float64(a[i]), float64(b[i])
			ab, aa, bb = ab+x*y, aa+x*x, bb+y*y
		}
		if c := ab / math.Sqrt(aa*bb+1e-12); c > fit {
			best, fit = e, c
		}
	}
	if math.IsInf(fit, -1) {
		return end, 0
	}
	return best, fit
}

// fft is an in-place radix-2 transform; len(x) must be a power of two.
func fft(x []complex128) {
	n := len(x)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		w := cmplx.Rect(1, -2*math.Pi/float64(size))
		for a := 0; a < n; a += size {
			u := complex(1, 0)
			for k := a; k < a+size/2; k++ {
				p, q := x[k], x[k+size/2]*u
				x[k], x[k+size/2] = p+q, p-q
				u *= w
			}
		}
	}
}
