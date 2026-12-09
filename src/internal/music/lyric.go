package music

import (
	"context"
	"errors"
	"strings"
	"time"
)

// A lyric attempt ends in one of these closed words. The page paints them
// beside the details row, so a reader can tell "this platform has no lyric"
// from "this platform refused the request".
const (
	LyricHit     = "hit"     // the source returned a lyric
	LyricNone    = "none"    // the source knows the track but has no lyric
	LyricMiss    = "miss"    // the source has no row for the same track
	LyricFailed  = "failed"  // the request failed
	LyricSkipped = "skipped" // the invocation was nearly out of time
)

// lyricCutoff is the time kept in hand before the host's invocation deadline.
// A chain that starts an attempt with less than this left would be killed
// halfway through it, so the attempt is skipped and reported instead.
const lyricCutoff = 1500 * time.Millisecond

// maxLyricDetailRunes bounds the diagnostic text one attempt carries back.
const maxLyricDetailRunes = 80

// errNoMatchingTrack says a source answered the search but named another
// song. It is a normal miss, not a failure.
var errNoMatchingTrack = errors.New("没有找到同一首歌")

// LyricAttempt records one source asked for a lyric, in the order it was
// asked. Source is the same key the page already uses for a row: a platform
// name, ViaFallback for the aggregator, or a package id for a plugin source.
type LyricAttempt struct {
	Source string `json:"source"`
	Result string `json:"result"`
	// Detail is one bounded sentence about a failure or a miss. It never
	// carries a response body or a request address.
	Detail string `json:"detail,omitempty"`
}

// LyricResult is one chain's outcome. Source names the attempt that answered;
// it stays empty when every source came back with nothing.
type LyricResult struct {
	Lyric    string
	Source   string
	Attempts []LyricAttempt
}

// ResolveLyric asks more than one source, in the order that is cheapest to
// the reader: the song's own platform (when its id means something there),
// then the aggregator, then every other platform by searching the title and
// artist. A platform that lacks the lyric, or is having a bad minute, no
// longer leaves the player with an empty pane. The chain stops at the first
// non-empty lyric; every attempt is reported so the page and the host's
// Debug operation log can show what was tried.
func ResolveLyric(
	ctx context.Context, song Song, sources map[string]Source, fallback *Fallback,
) LyricResult {
	var outcome LyricResult
	keyword := strings.TrimSpace(song.Title + " " + song.Artist)
	asked := make(map[string]bool, len(sources))

	// ask runs one source and reports its verdict. It returns true only when
	// the source produced the lyric, which ends the chain.
	ask := func(key string, read func(context.Context) (string, error)) bool {
		if ctx.Err() != nil || nearlyOutOfTime(ctx) {
			outcome.Attempts = append(outcome.Attempts,
				LyricAttempt{Source: key, Result: LyricSkipped})
			return false
		}
		text, err := read(ctx)
		switch {
		case errors.Is(err, errNoMatchingTrack):
			outcome.Attempts = append(outcome.Attempts,
				LyricAttempt{Source: key, Result: LyricMiss})
			return false
		case err != nil:
			outcome.Attempts = append(outcome.Attempts, LyricAttempt{
				Source: key, Result: LyricFailed, Detail: lyricDetail(err),
			})
			return false
		case strings.TrimSpace(text) == "":
			outcome.Attempts = append(outcome.Attempts,
				LyricAttempt{Source: key, Result: LyricNone})
			return false
		}
		outcome.Attempts = append(outcome.Attempts,
			LyricAttempt{Source: key, Result: LyricHit})
		outcome.Lyric = strings.TrimSpace(text)
		outcome.Source = key
		return true
	}

	// The song's own platform first, with the id the row already carries. A
	// row the aggregator produced names NetEase but its id must be read
	// through the aggregator, so it takes the chain below instead.
	if song.Via != ViaFallback && song.ID != "" {
		if source, ok := sources[song.Source]; ok {
			asked[song.Source] = true
			if ask(song.Source, func(ctx context.Context) (string, error) {
				return source.Lyric(ctx, song)
			}) {
				return outcome
			}
		}
	}

	if fallback != nil {
		if song.Source == "netease" && song.ID != "" {
			// Aggregator rows and native NetEase rows share the same numeric
			// id, so both the aggregator and NetEase's own endpoint can answer
			// without a search.
			if ask(ViaFallback, func(ctx context.Context) (string, error) {
				return fallback.Lyric(ctx, song)
			}) {
				return outcome
			}
			if !asked["netease"] {
				if source, ok := sources["netease"]; ok {
					asked["netease"] = true
					if ask("netease", func(ctx context.Context) (string, error) {
						return source.Lyric(ctx, song)
					}) {
						return outcome
					}
				}
			}
		} else if ask(ViaFallback, func(ctx context.Context) (string, error) {
			return fallbackLyricBySearch(ctx, fallback, song, keyword)
		}) {
			return outcome
		}
	}

	for _, name := range Names {
		if asked[name] {
			continue
		}
		source, ok := sources[name]
		if !ok {
			continue
		}
		if ask(name, func(ctx context.Context) (string, error) {
			return lyricBySearch(ctx, source, song, keyword)
		}) {
			return outcome
		}
	}
	return outcome
}

// lyricBySearch finds the same track on another platform and reads its lyric.
// A platform that has no row for the song is a miss, not a failure.
func lyricBySearch(ctx context.Context, source Source, want Song, keyword string) (string, error) {
	if keyword == "" {
		return "", errNoMatchingTrack
	}
	rows, err := source.Search(ctx, keyword, 10)
	if err != nil {
		return "", err
	}
	matched, found := closest(want, rows)
	if !found {
		return "", errNoMatchingTrack
	}
	return source.Lyric(ctx, matched)
}

// fallbackLyricBySearch is the aggregator half of lyricBySearch.
func fallbackLyricBySearch(
	ctx context.Context, fallback *Fallback, want Song, keyword string,
) (string, error) {
	if keyword == "" {
		return "", errNoMatchingTrack
	}
	rows, err := fallback.search(ctx, keyword, 10, false)
	if err != nil {
		return "", err
	}
	matched, found := closest(want, rows)
	if !found {
		return "", errNoMatchingTrack
	}
	return fallback.Lyric(ctx, matched)
}

// nearlyOutOfTime reports whether the invocation has less than lyricCutoff
// left. Without a deadline the chain is not the thing bounding the work.
func nearlyOutOfTime(ctx context.Context) bool {
	deadline, ok := ctx.Deadline()
	if !ok {
		return false
	}
	return time.Until(deadline) < lyricCutoff
}

func lyricDetail(err error) string {
	text := strings.TrimSpace(err.Error())
	runes := []rune(text)
	if len(runes) > maxLyricDetailRunes {
		text = string(runes[:maxLyricDetailRunes-1]) + "…"
	}
	return text
}
