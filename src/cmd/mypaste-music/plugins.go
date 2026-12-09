package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mypaste/com.mypaste.music/src/internal/host"
	"github.com/mypaste/com.mypaste.music/src/internal/music"
	"github.com/mypaste/com.mypaste.music/src/internal/ypm"
)

// The plugin manager replaces the old LX script list: a source is now a
// YesPlayMusic plugin installed from GitHub, run in its own JavaScript runtime
// and proxied through the host like every other request. The page never sees
// plugin code or the settings file; it draws cards from ypm.Info and sends
// one action per click.

const pluginSourcePrefix = "plugin:"

// pluginIDPattern is the id shape the plugin manifest already enforces.
var pluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// pluginEdit is one plugin-manager operation.
type pluginEdit struct {
	URL     string            `json:"url,omitempty"`
	Page    int               `json:"page,omitempty"`
	ID      string            `json:"id,omitempty"`
	Enabled *bool             `json:"enabled,omitempty"`
	Values  map[string]string `json:"values,omitempty"`
}

// candidate is the inspection result the page shows before installing.
type candidate struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Version     string        `json:"version,omitempty"`
	Description string        `json:"description,omitempty"`
	Author      string        `json:"author,omitempty"`
	Source      string        `json:"source,omitempty"`
	Stars       int           `json:"stars,omitempty"`
	Hosts       []string      `json:"hosts,omitempty"`
	Missing     []string      `json:"missing,omitempty"`
	Settings    []ypm.Setting `json:"settings,omitempty"`
	Files       int           `json:"files,omitempty"`
	Installed   string        `json:"installed,omitempty"`
	Update      bool          `json:"update,omitempty"`
}

// pluginStorage adapts the host's private key-value store to the plugin store.
type pluginStorage struct {
	client *host.Client
}

func (s pluginStorage) Read(ctx context.Context, key string) ([]byte, error) {
	return s.client.StorageRead(ctx, key)
}

func (s pluginStorage) Write(ctx context.Context, key string, data []byte) error {
	return s.client.StorageWrite(ctx, key, data)
}

func (s pluginStorage) Missing(err error) bool {
	return errors.Is(err, host.ErrMissingKey)
}

func loadPlugins(ctx context.Context, client *host.Client) (*ypm.Store, error) {
	return ypm.Load(ctx, pluginStorage{client: client})
}

// pluginFetch sends the browser's own GitHub requests through the host proxy,
// using the extension's manifest hosts. Plugin requests pass their own hosts.
func pluginFetch(client *host.Client) func(context.Context, ypm.NetworkRequest) (ypm.NetworkResponse, error) {
	return func(ctx context.Context, request ypm.NetworkRequest) (ypm.NetworkResponse, error) {
		answer, err := client.Network(ctx, host.NetworkRequest{
			URL: request.URL, Method: request.Method,
			Headers: request.Headers, Body: request.Body,
		})
		if err != nil {
			return ypm.NetworkResponse{}, err
		}
		return ypm.NetworkResponse{Status: answer.Status, ContentType: answer.ContentType, Body: answer.Body}, nil
	}
}

func pluginBrowser(client *host.Client) *ypm.GitHub {
	return &ypm.GitHub{Fetch: pluginFetch(client), UserAgent: "MyPaste-Music/" + Version}
}

// pluginAnswer is what the plugin actions add to the page's answer.
type pluginAnswer struct {
	Plugins   []ypm.Info `json:"plugins,omitempty"`
	Repos     []ypm.Repo `json:"repos,omitempty"`
	More      bool       `json:"more,omitempty"`
	Page      int        `json:"page,omitempty"`
	Candidate *candidate `json:"candidate,omitempty"`
}

// runPlugins handles every plugin.* action. It returns the answer JSON the
// page parses, or an error the host shows as the failure sentence.
func runPlugins(ctx context.Context, client *host.Client, action string, edit *pluginEdit) (string, error) {
	if edit == nil {
		edit = &pluginEdit{}
	}
	store, err := loadPlugins(ctx, client)
	if err != nil {
		return "", err
	}
	switch action {
	case "plugin.list":
		return encode(pluginAnswer{Plugins: store.Infos()})
	case "plugin.browse":
		return browsePlugins(ctx, client, store, edit)
	case "plugin.inspect":
		return inspectPlugin(ctx, client, store, edit)
	case "plugin.install":
		return installPlugin(ctx, client, store, edit)
	case "plugin.remove":
		if strings.TrimSpace(edit.ID) == "" {
			return "", errors.New("没有指定要删除的插件")
		}
		if !store.Remove(edit.ID) {
			return "", errors.New("这个插件没有安装")
		}
		if err := store.Save(ctx); err != nil {
			return "", err
		}
		return encode(pluginAnswer{Plugins: store.Infos()})
	case "plugin.toggle":
		if edit.Enabled == nil {
			return "", errors.New("没有指定启用状态")
		}
		if !store.SetEnabled(edit.ID, *edit.Enabled) {
			return "", errors.New("这个插件没有安装")
		}
		if err := store.Save(ctx); err != nil {
			return "", err
		}
		return encode(pluginAnswer{Plugins: store.Infos()})
	case "plugin.settings":
		if err := store.SetValues(edit.ID, edit.Values); err != nil {
			return "", err
		}
		if err := store.Save(ctx); err != nil {
			return "", err
		}
		return encode(pluginAnswer{Plugins: store.Infos()})
	}
	return "", errors.New("未知的插件操作")
}

// browsePlugins lists the topic's repositories, most starred first, and marks
// the ones already installed.
func browsePlugins(ctx context.Context, client *host.Client, store *ypm.Store, edit *pluginEdit) (string, error) {
	page := edit.Page
	if page < 1 {
		page = 1
	}
	repos, more, err := pluginBrowser(client).Search(ctx, page)
	if err != nil {
		return "", err
	}
	installed := make(map[string]string)
	for _, record := range store.Records() {
		manifest, err := ypm.ParseManifest([]byte(record.ManifestJSON))
		if err != nil {
			continue
		}
		installed[normalizeRepoURL(record.Source)] = manifest.Version
	}
	for index := range repos {
		repos[index].Installed = installed[normalizeRepoURL(repos[index].URL)]
	}
	return encode(pluginAnswer{Repos: repos, More: more, Page: page})
}

func inspectPlugin(ctx context.Context, client *host.Client, store *ypm.Store, edit *pluginEdit) (string, error) {
	ref, browse, err := ypm.ParseRepoInput(edit.URL)
	if err != nil {
		return "", err
	}
	if browse {
		return browsePlugins(ctx, client, store, edit)
	}
	pack, err := pluginBrowser(client).Inspect(ctx, ref)
	if err != nil {
		return "", err
	}
	hosts, missing, err := pack.Manifest.Hosts(nil)
	if err != nil {
		return "", err
	}
	answer := pluginAnswer{Candidate: &candidate{
		ID: pack.Manifest.ID, Name: pack.Manifest.Name, Version: pack.Manifest.Version,
		Description: pack.Manifest.Description, Author: pack.Manifest.Author,
		Source: pack.Repo.URL, Stars: pack.Repo.Stars, Hosts: hosts, Missing: missing,
		Settings: pack.Manifest.Settings, Files: len(pack.Files),
	}}
	if record, ok := store.Record(pack.Manifest.ID); ok {
		if manifest, ok := store.Manifest(pack.Manifest.ID); ok {
			answer.Candidate.Installed = manifest.Version
		}
		answer.Candidate.Update = record.ManifestJSON != pack.ManifestJSON
	}
	return encode(answer)
}

func installPlugin(ctx context.Context, client *host.Client, store *ypm.Store, edit *pluginEdit) (string, error) {
	ref, browse, err := ypm.ParseRepoInput(edit.URL)
	if err != nil {
		return "", err
	}
	if browse {
		return "", errors.New("请选择一个具体的插件仓库再安装")
	}
	pack, err := pluginBrowser(client).Inspect(ctx, ref)
	if err != nil {
		return "", err
	}
	if _, err := store.Install(&ypm.Record{
		ManifestJSON: pack.ManifestJSON,
		Source:       pack.Repo.URL,
		Stars:        pack.Repo.Stars,
		Files:        pack.Files,
	}); err != nil {
		return "", err
	}
	// The confirmation form may already carry the settings the plugin needs;
	// an unknown or oversized value fails the install before anything is
	// written, because the store is only saved at the end.
	if len(edit.Values) > 0 {
		if err := store.SetValues(pack.Manifest.ID, edit.Values); err != nil {
			return "", err
		}
	}
	if err := store.Save(ctx); err != nil {
		return "", err
	}
	return encode(pluginAnswer{Plugins: store.Infos()})
}

func normalizeRepoURL(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	value = strings.TrimPrefix(value, "https://")
	value = strings.TrimPrefix(value, "http://")
	value = strings.TrimSuffix(value, "/")
	value = strings.TrimSuffix(value, ".git")
	return value
}

// pluginSource reports whether a source string names an installed plugin and
// returns its id.
func pluginSource(source string) (string, bool) {
	if !strings.HasPrefix(source, pluginSourcePrefix) {
		return "", false
	}
	id := strings.TrimPrefix(source, pluginSourcePrefix)
	if !pluginIDPattern.MatchString(id) {
		return "", false
	}
	return id, true
}

// pluginInvocation loads one plugin's files, settings and storage for a run.
func pluginInvocation(ctx context.Context, client *host.Client, store *ypm.Store, id string) (ypm.Invocation, error) {
	record, ok := store.Record(id)
	if !ok {
		return ypm.Invocation{}, errors.New("这个插件没有安装")
	}
	if !record.Enabled {
		return ypm.Invocation{}, errors.New("这个插件已停用，先在插件页打开它")
	}
	manifest, ok := store.Manifest(id)
	if !ok {
		return ypm.Invocation{}, errors.New("插件 manifest 无法读取")
	}
	hosts, missing, err := manifest.Hosts(record.Values)
	if err != nil {
		return ypm.Invocation{}, err
	}
	if len(missing) > 0 {
		return ypm.Invocation{}, fmt.Errorf("先在这个插件的设置里填写：%s", strings.Join(missing, "、"))
	}
	return ypm.Invocation{
		Manifest: manifest, Files: record.Files, Values: record.Values,
		State: record.State, Hosts: hosts,
	}, nil
}

func pluginEngine(client *host.Client) *ypm.Engine {
	return &ypm.Engine{Client: client, Timeout: 18 * time.Second}
}

// pluginSearch runs the plugin's search export and converts its rows.
func pluginSearch(ctx context.Context, client *host.Client, store *ypm.Store, id, keyword string, limit int) ([]music.Song, error) {
	inv, err := pluginInvocation(ctx, client, store, id)
	if err != nil {
		return nil, err
	}
	result, err := pluginEngine(client).Run(ctx, inv, "search", map[string]any{
		"query": keyword, "kind": "tracks", "offset": 0,
	})
	if err != nil {
		return nil, err
	}
	if err := persistPluginState(ctx, client, store, id, result.State); err != nil {
		return nil, err
	}
	return tracksToSongs("plugin:"+id, result.Value, limit)
}

func pluginStream(ctx context.Context, client *host.Client, store *ypm.Store, id string, song music.Song) (music.Stream, error) {
	inv, err := pluginInvocation(ctx, client, store, id)
	if err != nil {
		return music.Stream{}, err
	}
	trackID := song.StreamID
	if trackID == "" {
		trackID = song.ID
	}
	result, err := pluginEngine(client).Run(ctx, inv, "stream", map[string]any{
		"id": trackID, "quality": "",
	})
	if err != nil {
		return music.Stream{}, err
	}
	if err := persistPluginState(ctx, client, store, id, result.State); err != nil {
		return music.Stream{}, err
	}
	var stream struct {
		URL     string `json:"url"`
		Quality string `json:"quality"`
	}
	if err := json.Unmarshal(result.Value, &stream); err != nil || strings.TrimSpace(stream.URL) == "" {
		return music.Stream{}, errors.New("插件没有给出播放地址")
	}
	parsed, err := url.Parse(stream.URL)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return music.Stream{}, errors.New("插件给出的播放地址无效")
	}
	return music.Stream{URL: stream.URL, Quality: stream.Quality}, nil
}

func pluginLyric(ctx context.Context, client *host.Client, store *ypm.Store, id string, song music.Song) (string, error) {
	inv, err := pluginInvocation(ctx, client, store, id)
	if err != nil {
		return "", err
	}
	trackID := song.LyricID
	if trackID == "" {
		trackID = song.ID
	}
	result, err := pluginEngine(client).Run(ctx, inv, "lyrics", map[string]any{"id": trackID})
	if err != nil {
		return "", err
	}
	if err := persistPluginState(ctx, client, store, id, result.State); err != nil {
		return "", err
	}
	var lyrics struct {
		LRC         string `json:"lrc"`
		Translation string `json:"translation"`
	}
	if err := json.Unmarshal(result.Value, &lyrics); err != nil {
		if text := strings.TrimSpace(string(result.Value)); text != "" && text != "null" {
			return "", nil
		}
		return "", nil
	}
	return strings.TrimSpace(lyrics.LRC), nil
}

// pluginLyricAttempt is the first row of a lyric chain: what the plugin source
// itself answered before the built-in sources were asked.
func pluginLyricAttempt(source string, pluginErr error) music.LyricAttempt {
	attempt := music.LyricAttempt{Source: source, Result: music.LyricNone}
	if pluginErr != nil {
		attempt.Result = music.LyricFailed
		text := strings.TrimSpace(pluginErr.Error())
		if runes := []rune(text); len(runes) > 80 {
			text = string(runes[:79]) + "…"
		}
		attempt.Detail = text
	}
	return attempt
}

func persistPluginState(ctx context.Context, client *host.Client, store *ypm.Store, id string, state map[string]json.RawMessage) error {
	if err := store.SetState(id, state); err != nil {
		return err
	}
	return store.Save(ctx)
}

// tracksToSongs keeps the fields the player shows and validates the rows a
// plugin returned. Anything malformed is dropped rather than drawn.
func tracksToSongs(source string, value json.RawMessage, limit int) ([]music.Song, error) {
	var answer struct {
		Tracks []struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Duration int64  `json:"duration"`
			Artists  []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Name     string `json:"name"`
				ImageURL string `json:"imageUrl"`
			} `json:"album"`
		} `json:"tracks"`
	}
	if err := json.Unmarshal(value, &answer); err != nil {
		return nil, errors.New("插件返回的搜索结果无法读取")
	}
	songs := make([]music.Song, 0, len(answer.Tracks))
	for _, track := range answer.Tracks {
		if len(songs) >= limit {
			break
		}
		id := strings.TrimSpace(track.ID)
		title := strings.TrimSpace(track.Name)
		if id == "" || title == "" || len(id) > maxTextBytes {
			continue
		}
		artists := make([]string, 0, len(track.Artists))
		for _, artist := range track.Artists {
			if name := strings.TrimSpace(artist.Name); name != "" {
				artists = append(artists, name)
			}
		}
		song := music.Song{
			Source: source, ID: id, Title: title,
			Artist: truncateText(strings.Join(artists, " / ")),
			Album:  truncateText(strings.TrimSpace(track.Album.Name)),
			Cover:  strings.TrimSpace(track.Album.ImageURL),
		}
		if track.Duration > 0 {
			song.Duration = int((track.Duration + 500) / 1000)
		}
		songs = append(songs, song)
	}
	return songs, nil
}

func truncateText(text string) string {
	if len(text) <= maxTextBytes {
		return text
	}
	cut := maxTextBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}
