package main

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/mypaste/com.mypaste.music/src/internal/music"
)

func TestPluginLyricAttemptDescribesWhatTheSourceAnswered(t *testing.T) {
	failed := pluginLyricAttempt("plugin:com.example.foo", errors.New("插件运行时没有响应"))
	if failed.Source != "plugin:com.example.foo" || failed.Result != music.LyricFailed ||
		failed.Detail != "插件运行时没有响应" {
		t.Fatalf("failed = %#v", failed)
	}
	none := pluginLyricAttempt("plugin:com.example.foo", nil)
	if none.Result != music.LyricNone || none.Detail != "" {
		t.Fatalf("none = %#v", none)
	}
}

func TestRecentSearchesKeepsTheNewestFive(t *testing.T) {
	kept := recentSearches([]string{
		" 晴天 ", "稻香", "", "晴天", "七里香", "夜曲", "以父之名", "告白气球",
	})
	want := []string{"晴天", "稻香", "七里香", "夜曲", "以父之名"}
	if len(kept) != len(want) {
		t.Fatalf("kept %d queries, want %d: %q", len(kept), len(want), kept)
	}
	for i := range want {
		if kept[i] != want[i] {
			t.Fatalf("query %d = %q, want %q", i, kept[i], want[i])
		}
	}
}

func TestRecentSearchesDropsAnOversizedKeyword(t *testing.T) {
	kept := recentSearches([]string{
		strings.Repeat("字", maxKeywordRunes+1), "稻香",
	})
	if len(kept) != 1 || kept[0] != "稻香" {
		t.Fatalf("kept %q, want [稻香]", kept)
	}
}

func TestDefaultStateStartsWithAnEmptySearchHistory(t *testing.T) {
	if got := defaultState().Searches; got == nil || len(got) != 0 {
		t.Fatalf("default searches = %#v, want an empty list", got)
	}
}

func TestPluginSourceSplitsOnlyThePluginPrefix(t *testing.T) {
	if id, ok := pluginSource("plugin:com.example.foo"); !ok || id != "com.example.foo" {
		t.Fatalf("id = %q, ok = %v", id, ok)
	}
	for _, value := range []string{"netease", "plugin:", "plugin:bad id", "plugin:UPPER"} {
		if _, ok := pluginSource(value); ok {
			t.Fatalf("%q was taken as a plugin source", value)
		}
	}
}

func TestNormalizeStateKeepsAPluginSource(t *testing.T) {
	if got := normalizeState(state{Source: "plugin:com.example.foo"}); got.Source != "plugin:com.example.foo" {
		t.Fatalf("source = %q", got.Source)
	}
	if got := normalizeState(state{Source: "plugin:Bad ID"}); got.Source != "netease" {
		t.Fatalf("source = %q, want netease", got.Source)
	}
}

func TestTracksToSongsReadsThePluginTrackShape(t *testing.T) {
	value := json.RawMessage(`{"tracks":[
		{"id":"a1","name":"晴天","duration":269000,
		 "artists":[{"name":"周杰伦"}],
		 "album":{"name":"叶惠美","imageUrl":"https://p1.music.126.net/a.jpg"}},
		{"id":"","name":"没有编号"},
		{"id":"b2","name":""}
	]}`)
	songs, err := tracksToSongs("plugin:demo", value, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(songs) != 1 {
		t.Fatalf("songs = %+v", songs)
	}
	got := songs[0]
	if got.Source != "plugin:demo" || got.ID != "a1" || got.Title != "晴天" ||
		got.Artist != "周杰伦" || got.Album != "叶惠美" || got.Duration != 269 {
		t.Fatalf("song = %+v", got)
	}
	if want := (music.Song{Source: "plugin:demo", ID: "a1", Title: "晴天",
		Artist: "周杰伦", Album: "叶惠美", Duration: 269,
		Cover: "https://p1.music.126.net/a.jpg"}); got != want {
		t.Fatalf("song = %+v, want %+v", got, want)
	}
}

func TestTracksToSongsHonoursTheLimit(t *testing.T) {
	value := json.RawMessage(`{"tracks":[{"id":"a","name":"一"},{"id":"b","name":"二"}]}`)
	songs, err := tracksToSongs("plugin:demo", value, 1)
	if err != nil || len(songs) != 1 || songs[0].ID != "a" {
		t.Fatalf("songs = %+v, err = %v", songs, err)
	}
}

func TestNormalizeRepoURLCanonicalisesOneRepository(t *testing.T) {
	pairs := map[string]string{
		"https://github.com/Owner/Repo":     "github.com/owner/repo",
		"http://github.com/owner/repo/":     "github.com/owner/repo",
		"https://github.com/owner/repo.git": "github.com/owner/repo",
	}
	for input, want := range pairs {
		if got := normalizeRepoURL(input); got != want {
			t.Fatalf("normalizeRepoURL(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSearchWithRescueAsksTheAggregatorOnlyForAFailedOrEmptyAnswer(t *testing.T) {
	row := music.Song{Source: music.ViaFallback, ID: "7", Title: "rescued"}
	rescued := false
	rescue := func() ([]music.Song, error) {
		rescued = true
		return []music.Song{row}, nil
	}

	songs, err := searchWithRescue(func() ([]music.Song, error) {
		return nil, errors.New("接口返回 500")
	}, rescue)
	if err != nil || len(songs) != 1 || songs[0].ID != "7" || !rescued {
		t.Fatalf("failed primary = %+v, err = %v, rescued = %v", songs, err, rescued)
	}

	rescued = false
	songs, err = searchWithRescue(func() ([]music.Song, error) {
		return []music.Song{}, nil
	}, rescue)
	if err != nil || len(songs) != 1 || songs[0].ID != "7" || !rescued {
		t.Fatalf("empty primary = %+v, err = %v, rescued = %v", songs, err, rescued)
	}

	rescued = false
	own := music.Song{Source: "qq", ID: "1", Title: "own"}
	songs, err = searchWithRescue(func() ([]music.Song, error) {
		return []music.Song{own}, nil
	}, rescue)
	if err != nil || len(songs) != 1 || songs[0].ID != "1" || rescued {
		t.Fatalf("answered primary = %+v, err = %v, rescued = %v", songs, err, rescued)
	}
}

func TestSearchWithRescueKeepsThePrimaryErrorWhenTheRescueFails(t *testing.T) {
	songs, err := searchWithRescue(func() ([]music.Song, error) {
		return nil, errors.New("接口返回 500")
	}, func() ([]music.Song, error) {
		return nil, errors.New("备用接口也不通")
	})
	if songs != nil || err == nil {
		t.Fatalf("songs = %+v, err = %v", songs, err)
	}

	songs, err = searchWithRescue(func() ([]music.Song, error) {
		return nil, nil
	}, func() ([]music.Song, error) {
		return nil, errors.New("备用接口也不通")
	})
	if err != nil || songs == nil || len(songs) != 0 {
		t.Fatalf("empty songs = %+v, err = %v", songs, err)
	}
}
