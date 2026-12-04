package lx

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

const sampleScript = `
const { EVENT_NAMES, request, on, send } = globalThis.lx;
const sources = { kw: { name: '酷我', actions: [], qualitys: ['320k'] } };
on(EVENT_NAMES.request, ({ source, action, info } = {}) => {
  return new Promise((resolve, reject) => {
    if (action !== 'musicUrl') return reject(new Error('bad action'));
    const rid = info.musicInfo.rid;
    request('https://api.example.com/v1/url?id=' + rid + '&q=' + info.type, {
      method: 'GET',
      headers: { 'User-Agent': 'x', 'Referer': 'https://api.example.com' }
    }, (err, resp) => {
      if (err) return reject(err);
      const data = JSON.parse(resp.body);
      if (!data.url) return reject(new Error('接口没有地址'));
      resolve(data.url);
    });
  });
});
send(EVENT_NAMES.inited, { openDevTools: false, sources });
`

type call struct {
	method  string
	target  string
	body    string
	headers map[string]string
}

func fakeFetch(status int, body string, got *[]call) Fetcher {
	return func(ctx context.Context, method, target string, data []byte, headers map[string]string) (int, string, []byte, error) {
		*got = append(*got, call{method: method, target: target, body: string(data), headers: headers})
		return status, "application/json", []byte(body), nil
	}
}

func TestResolveRunsSourceScript(t *testing.T) {
	calls := []call{}
	engine := Engine{
		Fetch:   fakeFetch(200, `{"url":"https://cdn.example.com/a.mp3"}`, &calls),
		Allowed: []string{"https://api.example.com"},
	}
	address, sources, err := engine.Resolve(context.Background(), Request{
		Script: sampleScript, Platform: "kw", Quality: "320k",
		MusicInfo: map[string]any{"rid": "123", "name": "歌"},
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if address != "https://cdn.example.com/a.mp3" {
		t.Fatalf("address = %q", address)
	}
	if len(sources) != 1 || sources[0] != "kw" {
		t.Fatalf("sources = %v", sources)
	}
	if len(calls) != 1 || calls[0].target != "https://api.example.com/v1/url?id=123&q=320k" {
		t.Fatalf("calls = %+v", calls)
	}
	if _, ok := calls[0].headers["Referer"]; ok {
		t.Fatalf("unsupported header reached the proxy: %+v", calls[0].headers)
	}
}

func TestResolveRefusesUndeclaredHostBeforeDialling(t *testing.T) {
	calls := []call{}
	engine := Engine{
		Fetch:   fakeFetch(200, `{"url":"https://cdn.example.com/a.mp3"}`, &calls),
		Allowed: []string{"https://other.example.com"},
	}
	_, _, err := engine.Resolve(context.Background(), Request{
		Script: sampleScript, Platform: "kw", Quality: "320k",
		MusicInfo: map[string]any{"rid": "123"},
	})
	var missing *MissingHostError
	if !errors.As(err, &missing) || missing.Origin != "https://api.example.com" {
		t.Fatalf("err = %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("dialled %d times", len(calls))
	}
}

func TestResolveRejectsUnsupportedPlatform(t *testing.T) {
	calls := []call{}
	engine := Engine{Fetch: fakeFetch(200, `{}`, &calls), Allowed: []string{"https://api.example.com"}}
	_, _, err := engine.Resolve(context.Background(), Request{
		Script: sampleScript, Platform: "wy", MusicInfo: map[string]any{"id": 1},
	})
	if err == nil || !strings.Contains(err.Error(), "不支持网易云音乐") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveReportsScriptError(t *testing.T) {
	calls := []call{}
	engine := Engine{
		Fetch:   fakeFetch(200, `{"nope":true}`, &calls),
		Allowed: []string{"https://api.example.com"},
	}
	_, _, err := engine.Resolve(context.Background(), Request{
		Script: sampleScript, Platform: "kw", MusicInfo: map[string]any{"rid": "9"},
	})
	if err == nil || err.Error() != "接口没有地址" {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveSupportsAsyncAwaitAndTimers(t *testing.T) {
	script := `
const { EVENT_NAMES, request, on, send } = globalThis.lx;
async function lookup(info) {
  const body = await new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error('请求超时')), 8000);
    request('https://api.example.com/url', { method: 'POST', body: { rid: info.musicInfo.rid } }, (err, resp) => {
      clearTimeout(timer);
      if (err) return reject(err);
      resolve(resp.body);
    });
  });
  return JSON.parse(body).data.url;
}
on(EVENT_NAMES.request, ({ source, action, info }) => lookup(info));
send(EVENT_NAMES.inited, { sources: { kw: {} } });
`
	calls := []call{}
	engine := Engine{
		Fetch:   fakeFetch(200, `{"data":{"url":"https://cdn.example.com/b.mp3"}}`, &calls),
		Allowed: []string{"https://api.example.com"},
	}
	address, _, err := engine.Resolve(context.Background(), Request{
		Script: script, Platform: "kw", MusicInfo: map[string]any{"rid": "7"},
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if address != "https://cdn.example.com/b.mp3" {
		t.Fatalf("address = %q", address)
	}
	if len(calls) != 1 || calls[0].method != "POST" || calls[0].body != `{"rid":"7"}` {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestStoreRoundTrip(t *testing.T) {
	store := Store{}
	source, err := store.Add("", sampleScript)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	if !validID(source.ID) || source.Name != "未命名音源" || !source.Enabled {
		t.Fatalf("source = %+v", source)
	}
	if len(source.Origins) != 1 || source.Origins[0] != "https://api.example.com" {
		t.Fatalf("origins = %v", source.Origins)
	}
	encoded, err := store.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	restored := ParseJSON(encoded)
	if len(restored.Sources) != 1 || restored.Sources[0].Script != strings.TrimSpace(sampleScript) {
		t.Fatalf("restored = %+v", restored)
	}
	again, err := restored.Add("", sampleScript)
	if err != nil || again.ID != source.ID {
		t.Fatalf("dedupe: %v %+v", err, again)
	}
	if !restored.SetEnabled(source.ID, false) || len(restored.Enabled()) != 0 {
		t.Fatalf("toggle failed")
	}
	if !restored.Remove(source.ID) || len(restored.Sources) != 0 {
		t.Fatalf("remove failed")
	}
}

func TestStoreMetadataAndWarnings(t *testing.T) {
	script := "/*!\n * @name 测试音源\n * @author 某人\n * @version 1.2.3\n * @description 说明文字\n */\nconst x = 1;"
	name, author, version, description := metadata(script)
	if name != "测试音源" || author != "某人" || version != "1.2.3" || description != "说明文字" {
		t.Fatalf("metadata = %q %q %q %q", name, author, version, description)
	}
	warnings := headerWarnings(`fetch(url, { headers: { 'Referer': 'x', 'X-Token': 'y' } })`)
	if len(warnings) != 1 || !strings.Contains(warnings[0], "referer") || !strings.Contains(warnings[0], "x-token") {
		t.Fatalf("warnings = %v", warnings)
	}
}

func TestSourceRejectsOversizedScript(t *testing.T) {
	store := Store{}
	if _, err := store.Add("", strings.Repeat("a", MaxScriptBytes+1)); err == nil {
		t.Fatal("oversized script accepted")
	}
}

func TestInfosOmitScripts(t *testing.T) {
	store := Store{}
	source, err := store.Add("", sampleScript)
	if err != nil {
		t.Fatalf("add: %v", err)
	}
	encoded, _ := json.Marshal(store.Infos())
	if strings.Contains(string(encoded), "EVENT_NAMES") || !strings.Contains(string(encoded), source.ID) {
		t.Fatalf("infos leaked script: %s", encoded)
	}
}

func TestCheckLoadsScriptWithoutDialling(t *testing.T) {
	engine := Engine{Allowed: []string{"https://api.example.com"}}
	platforms, err := engine.Check(context.Background(), sampleScript)
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if len(platforms) != 1 || platforms[0] != "kw" {
		t.Fatalf("platforms = %v", platforms)
	}
}

func TestCheckRejectsScriptWithoutInited(t *testing.T) {
	engine := Engine{}
	if _, err := engine.Check(context.Background(), "const x = 1;"); err == nil {
		t.Fatal("check accepted a script that never sends inited")
	}
}
