package music

import (
	"context"
	"strings"
	"testing"
)

// routed answers by the part of the address a request names, and records
// every address it saw so a test can prove a later source was never asked.
type routed struct {
	t     *testing.T
	seen  []string
	rules []struct {
		fragment string
		answer   func() (int, []byte, error)
	}
}

func (r *routed) on(fragment string, answer func() (int, []byte, error)) *routed {
	r.rules = append(r.rules, struct {
		fragment string
		answer   func() (int, []byte, error)
	}{fragment, answer})
	return r
}

func (r *routed) fetch(_ context.Context, _, address string, _ []byte) (int, []byte, error) {
	r.seen = append(r.seen, address)
	for _, rule := range r.rules {
		if strings.Contains(address, rule.fragment) {
			return rule.answer()
		}
	}
	r.t.Fatalf("unexpected request %q", address)
	return 0, nil, nil
}

func (r *routed) asked(fragment string) bool {
	for _, address := range r.seen {
		if strings.Contains(address, fragment) {
			return true
		}
	}
	return false
}

func lyricAttempts(outcome LyricResult) []string {
	words := make([]string, 0, len(outcome.Attempts))
	for _, attempt := range outcome.Attempts {
		words = append(words, attempt.Source+":"+attempt.Result)
	}
	return words
}

func TestResolveLyricAsksTheAggregatorThenThePlatformItself(t *testing.T) {
	net := &routed{t: t}
	net.on("types=lyric", func() (int, []byte, error) {
		return 200, []byte(`{"lyric":""}`), nil
	}).on("/api/song/lyric", func() (int, []byte, error) {
		return 200, []byte(`{"lrc":{"lyric":"[00:01.00] 沈むように"}}`), nil
	})
	sources, err := New(net.fetch)
	if err != nil {
		t.Fatal(err)
	}
	song := Song{
		Source: "netease", ID: "1409311773", Via: ViaFallback,
		Title: "夜に駆ける", Artist: "YOASOBI", LyricID: "1409311773",
	}
	outcome := ResolveLyric(context.Background(), song, sources, NewFallback(net.fetch))
	if outcome.Lyric != "[00:01.00] 沈むように" || outcome.Source != "netease" {
		t.Fatalf("outcome = %#v", outcome)
	}
	want := []string{ViaFallback + ":" + LyricNone, "netease:" + LyricHit}
	if got := lyricAttempts(outcome); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("attempts = %q, want %q", got, want)
	}
	if net.asked("musicu.fcg") || net.asked("search.kuwo.cn") {
		t.Fatal("a source after the hit was still asked")
	}
}

func TestResolveLyricSearchesAnotherPlatformWhenTheOwnOneFails(t *testing.T) {
	net := &routed{t: t}
	net.on("musicu.fcg", func() (int, []byte, error) {
		return 503, []byte("<html>busy</html>"), nil
	}).on("types=search", func() (int, []byte, error) {
		// The aggregator names a different track, so it is a miss, not a hit.
		return 200, []byte(`[{"id":"7","name":"晴天","artist":["周杰伦"],
			"url_id":"7","lyric_id":"7","source":"netease"}]`), nil
	}).on("api/search/get/web", func() (int, []byte, error) {
		return 200, []byte(`{"result":{"songs":[{"id":26659435,"name":"夜に駆ける",
			"artists":[{"name":"YOASOBI"}],"album":{}}]}}`), nil
	}).on("/api/song/detail", func() (int, []byte, error) {
		return 200, []byte(`{"songs":[]}`), nil
	}).on("/api/song/lyric", func() (int, []byte, error) {
		return 200, []byte(`{"lrc":{"lyric":"[00:01.00] 沈むように"}}`), nil
	})
	sources, err := New(net.fetch)
	if err != nil {
		t.Fatal(err)
	}
	song := Song{Source: "qq", ID: "qq-1", Title: "夜に駆ける", Artist: "YOASOBI"}
	outcome := ResolveLyric(context.Background(), song, sources, NewFallback(net.fetch))
	if outcome.Lyric == "" || outcome.Source != "netease" {
		t.Fatalf("outcome = %#v", outcome)
	}
	want := []string{"qq:" + LyricFailed, ViaFallback + ":" + LyricMiss, "netease:" + LyricHit}
	if got := lyricAttempts(outcome); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("attempts = %q, want %q", got, want)
	}
}

func emptySearches(net *routed) *routed {
	return net.on("music-api.gdstudio.xyz", func() (int, []byte, error) {
		return 404, nil, nil
	}).on("music.163.com", func() (int, []byte, error) {
		return 200, []byte(`{"result":{"songs":[]}}`), nil
	}).on("musicu.fcg", func() (int, []byte, error) {
		return 200, []byte(`{"req":{"code":0,"data":{"body":{"item_song":[]}}}}`), nil
	}).on("search.kuwo.cn", func() (int, []byte, error) {
		return 200, []byte(`{"abslist":[]}`), nil
	})
}

func TestResolveLyricReportsEveryAttemptWhenNothingAnswers(t *testing.T) {
	net := emptySearches(&routed{t: t})
	sources, err := New(net.fetch)
	if err != nil {
		t.Fatal(err)
	}
	song := Song{Source: "plugin:com.example.foo", ID: "p1", Title: "没有人听过的歌", Artist: "某人"}
	outcome := ResolveLyric(context.Background(), song, sources, NewFallback(net.fetch))
	if outcome.Lyric != "" || outcome.Source != "" {
		t.Fatalf("outcome = %#v", outcome)
	}
	want := []string{
		ViaFallback + ":" + LyricFailed,
		"netease:" + LyricMiss,
		"qq:" + LyricMiss,
		"kuwo:" + LyricMiss,
	}
	if got := lyricAttempts(outcome); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("attempts = %q, want %q", got, want)
	}
	if outcome.Attempts[0].Detail == "" {
		t.Fatalf("first attempt = %#v, want a detail", outcome.Attempts[0])
	}
	if !net.asked("music-api.gdstudio.xyz") || !net.asked("search.kuwo.cn") {
		t.Fatal("the chain did not ask every source")
	}
}
