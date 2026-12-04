package main

import (
	"context"
	"strings"
	"testing"

	"github.com/mypaste/com.mypaste.music/src/internal/lx"
)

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

const quietScript = `
const { EVENT_NAMES, on, send } = globalThis.lx;
on(EVENT_NAMES.request, () => { throw new Error('no url'); });
send(EVENT_NAMES.inited, { sources: { kw: { name: '酷我', actions: [] } } });
`

func TestCheckSourcesNamesMissingOrigins(t *testing.T) {
	store := lx.Store{Sources: []lx.Source{{ID: "0123456789ab",
		Enabled: true, Origins: []string{"https://api.example.com"}, Script: quietScript}}}
	rows := checkSources(context.Background(), store, map[string]any{})
	if len(rows) != 1 || rows[0].State != "warn" {
		t.Fatalf("rows = %+v", rows)
	}
	if len(rows[0].Missing) != 1 || rows[0].Missing[0] != "https://api.example.com" {
		t.Fatalf("missing = %v", rows[0].Missing)
	}
	authorized := map[string]any{"sourcehost1": "https://api.example.com"}
	rows = checkSources(context.Background(), store, authorized)
	if len(rows) != 1 || rows[0].State != "ok" || len(rows[0].Platforms) != 1 {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestCheckSourcesMarksUnloadableScript(t *testing.T) {
	store := lx.Store{Sources: []lx.Source{{ID: "0123456789ab", Script: "throw new Error('坏了');"}}}
	rows := checkSources(context.Background(), store, map[string]any{})
	if len(rows) != 1 || rows[0].State != "fail" || rows[0].Detail == "" {
		t.Fatalf("rows = %+v", rows)
	}
}
