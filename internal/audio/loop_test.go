package audio

import (
	"errors"
	"math"
	"math/rand/v2"
	"testing"
)

// tune plays a melody as plucked notes, half a second each.
func tune(notes []int, noise *rand.Rand) []float32 {
	const beat = loopRate / 2
	out := make([]float32, len(notes)*beat)
	for i, n := range notes {
		f := 220 * math.Pow(2, float64(n)/12)
		for j := range beat {
			t := float64(j) / loopRate
			v := math.Sin(2*math.Pi*f*t) + 0.4*math.Sin(4*math.Pi*f*t)
			out[i*beat+j] = float32(0.3*v*math.Exp(-3*t) + 0.002*noise.NormFloat64())
		}
	}
	return out
}

// An intro, a 60-note section played twice and an ending: the loop must be
// one pass of the section, 30 s.
func song() []float32 {
	r := rand.New(rand.NewPCG(1, 2))
	random := func(n int) []int {
		out := make([]int, n)
		for i := range out {
			out[i] = r.IntN(24)
		}
		return out
	}
	section := random(60)
	notes := append(random(16), section...)
	notes = append(append(notes, section...), random(16)...)
	return tune(notes, r)
}

func TestFindLoop(t *testing.T) {
	pcm := song()
	l, err := FindLoop(pcm, -1)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(l.End-l.Start-30) > 0.002 || l.Start < 7.5 || l.End > 69 || l.Match < 0.8 {
		t.Fatalf("loop: %+v", l)
	}
	l, err = FindLoop(pcm, 20.1) // a person's choice, a little late
	if err != nil || math.Abs(l.Start-20) > 0.02 || math.Abs(l.End-50) > 0.02 {
		t.Fatalf("from 20.1: %+v %v", l, err)
	}
}

func TestNoLoop(t *testing.T) {
	for _, pcm := range [][]float32{nil, song()[:10*loopRate], make([]float32, 60*loopRate)} {
		if l, err := FindLoop(pcm, -1); !errors.Is(err, ErrNoLoop) {
			t.Errorf("%d samples: %+v %v", len(pcm), l, err)
		}
	}
	if _, err := FindLoop(song(), 500); !errors.Is(err, ErrNoLoop) {
		t.Errorf("a start past the end: %v", err)
	}
}
