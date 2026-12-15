package library

import (
	"context"
	"fmt"
	"strings"

	"github.com/pridkett/mediagen/internal/audio"
	"github.com/pridkett/mediagen/internal/config"
	"github.com/pridkett/mediagen/internal/errs"
)

// SetLoop finds where a piece of music can loop and saves the two points on
// it, as Review would. A from of 0 or more keeps the start there and finds
// only the end.
func (l *Library) SetLoop(ctx context.Context, cfg *config.Config, ref string, from float64) (*Item, []string, error) {
	it, err := l.Get(ref)
	if err != nil {
		return nil, nil, err
	}
	if !strings.HasPrefix(it.MIMEType, "audio/") {
		return nil, nil, errs.New(errs.Validation, "only audio can loop").With("path", it.Path)
	}
	ffmpeg, err := EncoderFromConfig().FindFFmpeg()
	if err != nil {
		return nil, nil, err
	}
	pcm, err := audio.Decode(ctx, ffmpeg, it.Path)
	if err != nil {
		return nil, nil, err
	}
	loop, err := audio.FindLoop(pcm, from)
	if err != nil {
		return nil, nil, err
	}
	match := max(loop.Match, 0.01) // 0 means a person chose the points
	it, notes, err := l.Review(ctx, cfg, it.ID, Patch{Start: &loop.Start, End: &loop.End, LoopMatch: &match})
	if err != nil {
		return nil, nil, err
	}
	say := fmt.Sprintf("loops from %.1f s to %.1f s (%.0f s)", loop.Start, loop.End, loop.End-loop.Start)
	return it, append([]string{say}, notes...), nil
}
