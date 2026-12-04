package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mypaste/com.mypaste.music/src/internal/host"
	"github.com/mypaste/com.mypaste.music/src/internal/lx"
	"github.com/mypaste/com.mypaste.music/src/internal/music"
)

// sourcesKey is the one file the LX source list lives in. Scripts are kept
// here, never in the page state, so the page only ever holds metadata.
const sourcesKey = "sources.json"

// declaredHosts mirrors the manifest's runtime.networkHosts. The runtime keeps
// its own copy so a missing destination can be named before a host call is
// spent; a test pins the two lists together.
var declaredHosts = []string{
	"music.163.com",
	"c.y.qq.com",
	"u.y.qq.com",
	"search.kuwo.cn",
	"antiserver.kuwo.cn",
	"kbangserver.kuwo.cn",
	"m.kuwo.cn",
	"music-api.gdstudio.xyz",
}

// configuredHostKeys are the four settings the user fills with an origin.
var configuredHostKeys = []string{"sourcehost1", "sourcehost2", "sourcehost3", "sourcehost4"}

// sourceHealth is one row of the status list the page draws under 音源脚本.
type sourceHealth struct {
	ID        string   `json:"id"`
	State     string   `json:"state"` // ok | warn | fail
	Detail    string   `json:"detail,omitempty"`
	Platforms []string `json:"platforms,omitempty"`
	Missing   []string `json:"missing,omitempty"`
}

const (
	maxHealthDetailRunes = 160
	checkTimeout         = 8 * time.Second
)

// checkSources loads every stored script in the same sandbox the resolver
// uses, spending no host call. ok means it compiles, declares at least one
// platform, and every origin in its header is already authorized; warn names
// the settings still to fill (or says the script only starts while online);
// fail is a script that cannot load at all.
func checkSources(ctx context.Context, store lx.Store, settings map[string]any) []sourceHealth {
	allowed := allowedOrigins(settings)
	engine := lx.Engine{Allowed: allowed}
	health := make([]sourceHealth, 0, len(store.Sources))
	for _, source := range store.Sources {
		row := sourceHealth{ID: source.ID, State: "ok"}
		var missing []string
		for _, origin := range source.Origins {
			if !containsOrigin(allowed, origin) {
				missing = append(missing, origin)
			}
		}
		checkCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		platforms, err := engine.Check(checkCtx, source.Script)
		cancel()
		switch {
		case err != nil && strings.Contains(err.Error(), "音源检查不发起网络请求"):
			row.State = "warn"
			row.Detail = "载入时就要求联网，本次检查未能验证"
		case err != nil:
			row.State = "fail"
			row.Detail = clipDetail(err.Error())
		default:
			row.Platforms = platforms
			if len(missing) > 0 {
				row.State = "warn"
				row.Missing = missing
				row.Detail = "缺少网络目的地：" + strings.Join(missing, "、")
			}
		}
		health = append(health, row)
	}
	return health
}

func containsOrigin(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}

func clipDetail(text string) string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) <= maxHealthDetailRunes {
		return string(runes)
	}
	return string(runes[:maxHealthDetailRunes-1]) + "…"
}

func loadSources(ctx context.Context, client *host.Client) (lx.Store, error) {
	data, err := client.StorageRead(ctx, sourcesKey)
	if errors.Is(err, host.ErrMissingKey) {
		return lx.Store{Sources: []lx.Source{}}, nil
	}
	if err != nil {
		return lx.Store{}, err
	}
	return lx.ParseJSON(data), nil
}

func saveSources(ctx context.Context, client *host.Client, store lx.Store) error {
	data, err := store.Encode()
	if err != nil {
		return err
	}
	return client.StorageWrite(ctx, sourcesKey, data)
}

// allowedOrigins is the same destination list the host proxy enforces: the
// manifest's bare hosts (HTTPS on 443) plus the origins the user typed into
// the four 音源接口 settings. Keeping the copy here lets the engine refuse a
// destination with its name and the exact setting to fill, before the proxy
// answers with a generic refusal.
func allowedOrigins(settings map[string]any) []string {
	origins := make([]string, 0, len(declaredHosts)+len(configuredHostKeys))
	for _, name := range declaredHosts {
		origins = append(origins, "https://"+name)
	}
	for _, key := range configuredHostKeys {
		raw, ok := settings[key]
		if !ok {
			continue
		}
		value, ok := raw.(string)
		if !ok {
			continue
		}
		if origin, ok := configuredOrigin(value); ok {
			origins = append(origins, origin)
		}
	}
	return origins
}

// configuredOrigin canonicalizes one typed setting the way the host does:
// scheme, lowercase host and a non-default port. A path, query, fragment or
// credentials make the value unusable, so it is ignored here; the host's
// settings page rejects it at save time.
func configuredOrigin(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.User != nil || parsed.Hostname() == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", false
	}
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	origin := scheme + "://" + strings.ToLower(parsed.Hostname())
	if port != "" {
		origin += ":" + port
	}
	return origin, true
}

// lxMusicInfo shapes a row the way LX sources expect the platform's own
// musicInfo: NetEase by numeric id, QQ by songmid, Kuwo by rid.
func lxMusicInfo(song music.Song) (string, map[string]any, bool) {
	info := map[string]any{
		"name":      song.Title,
		"singer":    song.Artist,
		"albumName": song.Album,
		"picUrl":    song.Cover,
	}
	if song.Duration > 0 {
		info["interval"] = song.Duration
		info["duration"] = song.Duration
	}
	switch song.Source {
	case "netease":
		info["id"] = idValue(song.ID)
		info["source"] = "netease"
		return "wy", info, true
	case "qq":
		info["songmid"] = song.ID
		info["id"] = song.ID
		info["source"] = "qq"
		return "tx", info, true
	case "kuwo":
		info["rid"] = song.ID
		info["songId"] = song.ID
		info["id"] = song.ID
		info["source"] = "kuwo"
		return "kw", info, true
	}
	return "", nil, false
}

func idValue(id string) any {
	if number, err := strconv.ParseInt(id, 10, 64); err == nil {
		return number
	}
	return id
}

func lxFetcher(client *host.Client) lx.Fetcher {
	return func(ctx context.Context, method, target string, body []byte, headers map[string]string) (int, string, []byte, error) {
		response, err := client.Network(ctx, host.NetworkRequest{
			URL: target, Method: method, Headers: headers, Body: string(body),
		})
		if err != nil {
			return 0, "", nil, err
		}
		return response.Status, response.ContentType, []byte(response.Body), nil
	}
}

// resolveWithLX tries every enabled source that supports the song's platform,
// in stored order, and returns the first address. The error is the most
// actionable one: a missing host names the setting to fill; otherwise the
// first two script failures are summarized.
func resolveWithLX(
	ctx context.Context, client *host.Client, store lx.Store,
	song music.Song, settings map[string]any,
) (address, sourceName string, err error) {
	platform, info, ok := lxMusicInfo(song)
	if !ok {
		return "", "", errors.New("这个平台的歌不能交给音源脚本")
	}
	enabled := store.Enabled()
	if len(enabled) == 0 {
		return "", "", errors.New("还没有启用音源脚本")
	}
	engine := lx.Engine{Fetch: lxFetcher(client), Allowed: allowedOrigins(settings)}
	failures := make([]string, 0, 2)
	missing := make([]string, 0, 2)
	for _, source := range enabled {
		address, _, resolveErr := engine.Resolve(ctx, lx.Request{
			Script: source.Script, Platform: platform,
			MusicInfo: info, Quality: "320k",
		})
		if resolveErr == nil {
			return address, source.Name, nil
		}
		var missingHost *lx.MissingHostError
		if errors.As(resolveErr, &missingHost) {
			if !containsString(missing, missingHost.Origin) {
				missing = append(missing, missingHost.Origin)
			}
			continue
		}
		if len(failures) < 2 {
			failures = append(failures, source.Name+"："+resolveErr.Error())
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		return "", "", missingHostsError(missing)
	}
	if len(failures) == 0 {
		return "", "", errors.New("音源脚本都不支持这个平台")
	}
	return "", "", errors.New("音源脚本没能取到地址：" + strings.Join(failures, "；"))
}

func missingHostsError(origins []string) error {
	return fmt.Errorf(
		"音源要访问 %s，但宿主只允许已声明的主机。请在 设置 › 扩展 › 音乐播放器 的「音源接口」里填入这个地址（最多 4 个），然后重试",
		strings.Join(origins, "、"),
	)
}

func containsString(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}
