package ypm

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mypaste/com.mypaste.music/src/internal/host"
)

func TestManifestResolvesDeclaredAndTypedHosts(t *testing.T) {
	manifest, err := ParseManifest([]byte(`{
		"id": "com.example.demo", "name": "示例源", "version": "1.2.0",
		"main": "index.js", "playback": "stream",
		"permissions": {"network": ["api.example.com", "*.cdn.example.com", "{setting:server}"]},
		"settings": [{"key": "server", "label": "服务地址"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	hosts, missing, err := manifest.Hosts(map[string]string{"server": "http://192.168.1.5:8096"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"api.example.com", "*.cdn.example.com", "http://192.168.1.5:8096"}
	if strings.Join(hosts, ",") != strings.Join(want, ",") {
		t.Fatalf("hosts = %v, want %v", hosts, want)
	}
	if len(missing) != 0 {
		t.Fatalf("missing = %v", missing)
	}
	_, missing, err = manifest.Hosts(nil)
	if err != nil || len(missing) != 1 || missing[0] != "server" {
		t.Fatalf("missing = %v, err = %v", missing, err)
	}
}

// The official Last.fm plugin names its fields apiKey and sharedSecret; a
// keys-only-lowercase rule refused it and the 洛雪 plugin's sourceUrl with
// it.
func TestManifestAcceptsCamelCaseSettingKeys(t *testing.T) {
	manifest, err := ParseManifest([]byte(`{
		"id": "fm.lastfm", "name": "Last.fm",
		"permissions": {"network": ["{setting:apiKey}"]},
		"settings": [{"key": "apiKey", "label": "API key"}, {"key": "sharedSecret", "label": "Shared secret", "type": "password"}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Settings[0].Key != "apiKey" || manifest.Settings[1].Key != "sharedSecret" {
		t.Fatalf("settings = %+v", manifest.Settings)
	}
	hosts, missing, err := manifest.Hosts(map[string]string{"apiKey": "https://ws.audioscrobbler.com"})
	if err != nil || len(missing) != 0 || hosts[0] != "https://ws.audioscrobbler.com" {
		t.Fatalf("hosts = %v, missing = %v, err = %v", hosts, missing, err)
	}
}

func TestManifestRefusesUnboundedNetwork(t *testing.T) {
	_, err := ParseManifest([]byte(`{"id":"a.b","name":"x","permissions":{"network":["*"]}}`))
	if err == nil || !strings.Contains(err.Error(), "任意主机") {
		t.Fatalf("err = %v", err)
	}
}

func TestManifestRefusesLocalProcesses(t *testing.T) {
	_, err := ParseManifest([]byte(`{"id":"a.b","name":"x","permissions":{"process":["ffmpeg"]}}`))
	if err == nil || !strings.Contains(err.Error(), "process") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseRepoInputReadsURLsAndTopic(t *testing.T) {
	cases := map[string]RepoRef{
		"https://github.com/qier222/YesPlayMusic":             {Owner: "qier222", Name: "YesPlayMusic"},
		"https://github.com/owner/repo.git":                   {Owner: "owner", Name: "repo"},
		"owner/repo":                                          {Owner: "owner", Name: "repo"},
		"https://github.com/owner/repo/tree/main/plugins/one": {Owner: "owner", Name: "repo", Branch: "main", Dir: "plugins/one"},
	}
	for input, want := range cases {
		got, browse, err := ParseRepoInput(input)
		if err != nil || browse || got != want {
			t.Fatalf("ParseRepoInput(%q) = %+v, %v, %v; want %+v", input, got, browse, err, want)
		}
	}
	if _, browse, err := ParseRepoInput("https://github.com/topics/yesplaymusic-plugin"); err != nil || !browse {
		t.Fatalf("topic input: browse = %v, err = %v", browse, err)
	}
}

type memoryStorage struct {
	data map[string][]byte
}

func (m memoryStorage) Read(ctx context.Context, key string) ([]byte, error) {
	data, ok := m.data[key]
	if !ok {
		return nil, host.ErrMissingKey
	}
	return data, nil
}

func (m memoryStorage) Write(ctx context.Context, key string, data []byte) error {
	m.data[key] = data
	return nil
}

func (m memoryStorage) Missing(err error) bool { return errors.Is(err, host.ErrMissingKey) }

func TestStoreKeepsSettingsAcrossAReinstall(t *testing.T) {
	storage := memoryStorage{data: map[string][]byte{}}
	store, err := Load(context.Background(), storage)
	if err != nil {
		t.Fatal(err)
	}
	record := &Record{
		ManifestJSON: `{"id":"com.example.demo","name":"示例源","version":"1.0.0",
			"permissions":{"network":["{setting:server}"]},
			"settings":[{"key":"server","label":"服务地址"}]}`,
		Source: "github.com/owner/demo",
		Files:  map[string]string{"index.js": "export const search = () => ({tracks: []});"},
	}
	if _, err := store.Install(record); err != nil {
		t.Fatal(err)
	}
	if err := store.SetValues("com.example.demo", map[string]string{"server": "https://api.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(context.Background()); err != nil {
		t.Fatal(err)
	}
	reopened, err := Load(context.Background(), storage)
	if err != nil {
		t.Fatal(err)
	}
	upgrade := &Record{
		ManifestJSON: `{"id":"com.example.demo","name":"示例源","version":"1.1.0",
			"permissions":{"network":["{setting:server}"]},
			"settings":[{"key":"server","label":"服务地址"}]}`,
		Source: "github.com/owner/demo",
		Files:  map[string]string{"index.js": "export const search = () => ({tracks: []});"},
	}
	if _, err := reopened.Install(upgrade); err != nil {
		t.Fatal(err)
	}
	infos := reopened.Infos()
	if len(infos) != 1 || infos[0].Values["server"] != "https://api.example.com" {
		t.Fatalf("infos = %+v", infos)
	}
	if infos[0].Hosts[0] != "https://api.example.com" {
		t.Fatalf("hosts = %v", infos[0].Hosts)
	}
}

// fakeHost answers host calls from a function, so the engine can be tested
// without the real host.
func fakeHost(t *testing.T, answer func(call fakeCall) (json.RawMessage, error)) (*host.Client, func()) {
	t.Helper()
	callReader, callWriter := io.Pipe()
	replyReader, replyWriter := io.Pipe()
	client := host.NewClient(replyReader, callWriter)
	done := make(chan struct{})
	go func() {
		defer close(done)
		scanner := bufio.NewScanner(callReader)
		scanner.Buffer(make([]byte, 1<<20), 1<<20)
		for scanner.Scan() {
			var call fakeCall
			if err := json.Unmarshal(scanner.Bytes(), &call); err != nil {
				return
			}
			result, err := answer(call)
			response := map[string]any{"type": "hostCallResult", "id": call.ID, "ok": err == nil}
			if err != nil {
				response["error"] = err.Error()
			} else {
				response["result"] = result
			}
			line, _ := json.Marshal(response)
			if _, writeErr := replyWriter.Write(append(line, '\n')); writeErr != nil {
				return
			}
		}
	}()
	return client, func() {
		callWriter.Close()
		replyWriter.Close()
		<-done
	}
}

type fakeCall struct {
	ID      string          `json:"id"`
	Service string          `json:"service"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func TestEngineRunsSearchThroughTheHostProxy(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	client, stop := fakeHost(t, func(call fakeCall) (json.RawMessage, error) {
		mu.Lock()
		defer mu.Unlock()
		seen = append(seen, call.Service+" "+string(call.Params))
		if call.Service != "network.outbound" {
			return nil, errors.New("unexpected service " + call.Service)
		}
		return json.RawMessage(`{"status":200,"contentType":"application/json",
			"body":"{\"tracks\":[{\"id\":\"1\",\"name\":\"晴天\",\"duration\":269000}]}"}`), nil
	})
	defer stop()

	manifest, err := ParseManifest([]byte(`{"id":"com.example.demo","name":"示例源",
		"main":"index.js","permissions":{"network":["api.example.com"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Client: client, Timeout: 10 * time.Second}
	result, err := engine.Run(context.Background(), Invocation{
		Manifest: manifest,
		Files: map[string]string{"index.js": `
			export async function search({ query }) {
				const response = await fetch("https://api.example.com/search?q=" + encodeURIComponent(query), {
					headers: { Cookie: "token=abc" },
				});
				const data = await response.json();
				host.storage.set("last", query);
				return { tracks: data.tracks, more: false };
			}`},
		Hosts: []string{"api.example.com"},
	}, "search", map[string]any{"query": "晴天"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(result.Value), `"晴天"`) {
		t.Fatalf("value = %s", result.Value)
	}
	if string(result.State["last"]) != `"晴天"` {
		t.Fatalf("state = %s", result.State["last"])
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 || !strings.Contains(seen[0], `"hosts":["api.example.com"]`) {
		t.Fatalf("host calls = %v", seen)
	}
	if !strings.Contains(seen[0], `"Cookie":"token=abc"`) {
		t.Fatalf("headers were not forwarded: %s", seen[0])
	}
}

func TestEngineRefusesAnUndeclaredHost(t *testing.T) {
	client, stop := fakeHost(t, func(call fakeCall) (json.RawMessage, error) {
		return nil, errors.New("the host should never see this request")
	})
	defer stop()
	manifest, err := ParseManifest([]byte(`{"id":"com.example.demo","name":"示例源",
		"main":"index.js","permissions":{"network":["api.example.com"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	engine := &Engine{Client: client, Timeout: 10 * time.Second}
	_, err = engine.Run(context.Background(), Invocation{
		Manifest: manifest,
		Files: map[string]string{"index.js": `
			export async function search() {
				return await fetch("https://evil.example.org/");
			}`},
		Hosts: []string{"api.example.com"},
	}, "search", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "evil.example.org") {
		t.Fatalf("err = %v", err)
	}
}
