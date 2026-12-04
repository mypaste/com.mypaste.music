// Package ypm runs YesPlayMusic plugins inside this extension.
//
// A plugin is a folder with plugin.json and an ES module. YesPlayMusic gives
// each plugin its own QuickJS thread and a small host object; this package
// gives it the same shape inside the player's own sandbox, with one
// difference that matters for this app: every request still leaves through
// the host's network proxy, which knows the plugin's declared hosts from the
// managed destination list (D-1297). Nothing here opens a socket or a file.
//
// The protocol is https://github.com/qier222/YesPlayMusic/blob/main/docs/plugins.zh-CN.md.
// This package implements the subset a music source needs: manifest parsing,
// the settings/hosts rules, the files a plugin ships, and the exports search,
// stream and lyrics. Process, IPC, player and file-API permissions have no
// equivalent here and are refused at install instead of silently ignored.
package ypm

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// MaxNetworkEntries matches the host's per-request managed destination cap.
const MaxNetworkEntries = 32

const (
	maxIDBytes      = 64
	maxNameRunes    = 64
	maxVersionBytes = 32
	maxDescription  = 280
	maxAuthorBytes  = 80
	maxSettings     = 16
	maxSettingLabel = 40
	maxMainPath     = 160
)

var (
	idPattern       = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	settingKeyRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,39}$`)
	hostnameRe      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$`)
	modulePathRe    = regexp.MustCompile(`^[A-Za-z0-9._\-/]+\.(?:js|mjs)$`)
	settingRefRe    = regexp.MustCompile(`^\{setting:([^}]*)\}$`)
	repositoryRefRe = regexp.MustCompile(`^(?:https://github\.com/)?([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+?)(?:\.git)?/?$`)
)

// Setting is one entry of the plugin's own settings form.
type Setting struct {
	Key     string        `json:"key"`
	Label   string        `json:"label,omitempty"`
	Help    string        `json:"help,omitempty"`
	Type    string        `json:"type,omitempty"` // empty = text; password | boolean | select
	Link    string        `json:"link,omitempty"`
	Options []SettingItem `json:"options,omitempty"`
}

// SettingItem is one choice of a select setting.
type SettingItem struct {
	Value string `json:"value"`
	Label string `json:"label,omitempty"`
}

// Manifest is the part of plugin.json this player understands.
type Manifest struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Version     string    `json:"version,omitempty"`
	Description string    `json:"description,omitempty"`
	Author      string    `json:"author,omitempty"`
	Repository  string    `json:"repository,omitempty"`
	Icon        string    `json:"icon,omitempty"`
	Main        string    `json:"main,omitempty"`
	Playback    string    `json:"playback,omitempty"`
	Settings    []Setting `json:"settings,omitempty"`
	Permissions perms     `json:"permissions,omitempty"`
	Raw         []byte    `json:"-"`

	// Source records where the package came from: the repository URL, or
	// "手动放入" for a package copied in by hand. Stars is the repository's
	// count at install time, shown on the card; it is a fact about the source,
	// not a judgement about the plugin.
	Source string `json:"-"`
	Stars  int    `json:"-"`
}

type perms struct {
	Network []string        `json:"network,omitempty"`
	Process json.RawMessage `json:"process,omitempty"`
	IPC     json.RawMessage `json:"ipc,omitempty"`
	Player  json.RawMessage `json:"player,omitempty"`
}

// ParseManifest validates one plugin.json. The refusals name the field, so a
// hand-picked repository that is not a YPM plugin says why instead of
// installing something that cannot run.
func ParseManifest(data []byte) (Manifest, error) {
	var raw struct {
		ID          string          `json:"id"`
		Name        string          `json:"name"`
		Version     string          `json:"version"`
		Description string          `json:"description"`
		Author      json.RawMessage `json:"author"`
		Repository  json.RawMessage `json:"repository"`
		Icon        string          `json:"icon"`
		MinApp      string          `json:"minAppVersion"`
		Main        string          `json:"main"`
		Playback    string          `json:"playback"`
		Settings    []Setting       `json:"settings"`
		Permissions perms           `json:"permissions"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Manifest{}, errors.New("plugin.json 不是有效的 JSON")
	}
	_ = raw.MinApp // the player's version numbers are its own; this is informational
	id := strings.TrimSpace(raw.ID)
	if !idPattern.MatchString(id) || id == "local" {
		return Manifest{}, errors.New("插件 id 无效：应为小写字母、数字和 . _ -，最长 64 个字符且不能是 local")
	}
	name := strings.TrimSpace(raw.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameRunes {
		return Manifest{}, errors.New("插件缺少名字，或名字超过 64 个字")
	}
	main := strings.TrimSpace(raw.Main)
	if main == "" {
		main = "index.js"
	}
	if err := validModulePath(main); err != nil {
		return Manifest{}, fmt.Errorf("插件入口无效：%w", err)
	}
	playback := strings.TrimSpace(raw.Playback)
	if playback != "" && playback != "stream" {
		return Manifest{}, fmt.Errorf("播放方式 %q 不受支持：这里只能播放插件给出的地址（stream）", playback)
	}
	if len(raw.Permissions.Process) > 0 && !emptyJSON(raw.Permissions.Process) {
		return Manifest{}, errors.New("插件要启动本机程序（permissions.process），这里不支持")
	}
	if len(raw.Permissions.IPC) > 0 && !emptyJSON(raw.Permissions.IPC) {
		return Manifest{}, errors.New("插件要连接本机应用通道（permissions.ipc），这里不支持")
	}
	if len(raw.Settings) > maxSettings {
		return Manifest{}, fmt.Errorf("插件设置最多 %d 项", maxSettings)
	}
	settings := make([]Setting, 0, len(raw.Settings))
	seenSettings := make(map[string]bool, len(raw.Settings))
	for _, setting := range raw.Settings {
		key := strings.TrimSpace(setting.Key)
		if !settingKeyRe.MatchString(key) {
			return Manifest{}, fmt.Errorf("插件设置键无效：%q", setting.Key)
		}
		if seenSettings[key] {
			return Manifest{}, fmt.Errorf("插件设置键重复：%s", key)
		}
		seenSettings[key] = true
		if setting.Type != "" && setting.Type != "password" &&
			setting.Type != "boolean" && setting.Type != "select" {
			// Unknown input types render as text rather than failing the
			// install: the protocol only says the page shows a field.
			setting.Type = ""
		}
		if setting.Type == "select" && len(setting.Options) == 0 {
			setting.Type = ""
		}
		setting.Key = key
		settings = append(settings, setting)
	}
	network := make([]string, 0, len(raw.Permissions.Network))
	for _, entry := range raw.Permissions.Network {
		normalized, err := normalizeNetworkEntry(entry, seenSettings)
		if err != nil {
			return Manifest{}, err
		}
		network = append(network, normalized)
	}
	if len(network) > MaxNetworkEntries {
		return Manifest{}, fmt.Errorf("插件声明的网络目的地最多 %d 个", MaxNetworkEntries)
	}
	description := strings.TrimSpace(raw.Description)
	if utf8.RuneCountInString(description) > maxDescription {
		description = truncateRunes(description, maxDescription)
	}
	return Manifest{
		ID: id, Name: name, Version: strings.TrimSpace(raw.Version),
		Description: description,
		Author:      jsonName(raw.Author),
		Repository:  jsonURL(raw.Repository),
		Icon:        strings.TrimSpace(raw.Icon),
		Main:        main,
		Playback:    playback,
		Settings:    settings,
		Permissions: perms{Network: network},
		Raw:         data,
	}, nil
}

func validModulePath(path string) error {
	if len(path) > maxMainPath || !modulePathRe.MatchString(path) ||
		strings.Contains(path, "..") || strings.HasPrefix(path, "/") {
		return errors.New("入口必须是插件目录内的 .js 或 .mjs 文件")
	}
	return nil
}

func emptyJSON(raw json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(raw))
	return trimmed == "" || trimmed == "null" || trimmed == "false" ||
		trimmed == "{}" || trimmed == "[]"
}

// normalizeNetworkEntry keeps the three shapes the host's managed list
// accepts, and resolves the protocol's setting placeholder to the key it
// names. "*" is refused: it is the one permission this player cannot promise,
// because every request must name a finite destination list.
func normalizeNetworkEntry(entry string, settings map[string]bool) (string, error) {
	value := strings.TrimSpace(entry)
	if value == "" {
		return "", errors.New("插件的网络权限里有空条目")
	}
	if value == "*" {
		return "", errors.New("插件要求访问任意主机（*），这里不支持：请安装声明了具体主机的插件")
	}
	if match := settingRefRe.FindStringSubmatch(value); match != nil {
		key := strings.TrimSpace(match[1])
		if !settings[key] {
			return "", fmt.Errorf("网络权限引用了未声明的设置 %q", key)
		}
		return "{setting:" + key + "}", nil
	}
	if strings.HasPrefix(value, "*.") {
		suffix := strings.ToLower(value[2:])
		if !hostnameRe.MatchString(suffix) {
			return "", fmt.Errorf("网络权限里的通配主机无效：%q", entry)
		}
		return "*." + suffix, nil
	}
	host := strings.ToLower(value)
	if !hostnameRe.MatchString(host) {
		return "", fmt.Errorf("网络权限里的主机无效：%q（只接受主机名、*.后缀或 {setting:键}）", entry)
	}
	return host, nil
}

// Hosts resolves the destinations one invocation may reach: the plugin's
// declared hosts, with {setting:key} replaced by the value the user typed.
// Missing values are returned separately so the page can name the field to
// fill instead of failing an opaque request.
func (m Manifest) Hosts(values map[string]string) (hosts []string, missing []string, err error) {
	seen := make(map[string]bool, len(m.Permissions.Network))
	out := make([]string, 0, len(m.Permissions.Network))
	for _, entry := range m.Permissions.Network {
		if match := settingRefRe.FindStringSubmatch(entry); match != nil {
			key := match[1]
			raw := strings.TrimSpace(values[key])
			if raw == "" {
				missing = append(missing, key)
				continue
			}
			host, ok := resolveSettingHost(raw)
			if !ok {
				return nil, nil, fmt.Errorf("设置「%s」不是可用的地址：%s", settingLabel(m, key), raw)
			}
			if !seen[host] {
				seen[host] = true
				out = append(out, host)
			}
			continue
		}
		if !seen[entry] {
			seen[entry] = true
			out = append(out, entry)
		}
	}
	if len(out) > MaxNetworkEntries {
		return nil, nil, fmt.Errorf("插件本次需要 %d 个网络目的地，超过上限 %d", len(out), MaxNetworkEntries)
	}
	return out, missing, nil
}

// resolveSettingHost turns a typed setting value into a managed destination:
// a full http(s) origin when it carries a scheme, otherwise a bare hostname.
func resolveSettingHost(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || len(value) > 300 {
		return "", false
	}
	if strings.Contains(value, "://") {
		scheme, host, port, ok := splitOrigin(value)
		if !ok {
			return "", false
		}
		if port == "" {
			return scheme + "://" + host, true
		}
		return scheme + "://" + host + ":" + port, true
	}
	host := strings.ToLower(value)
	if !hostnameRe.MatchString(host) {
		return "", false
	}
	return host, true
}

func settingLabel(m Manifest, key string) string {
	for _, setting := range m.Settings {
		if setting.Key == key && strings.TrimSpace(setting.Label) != "" {
			return setting.Label
		}
	}
	return key
}

func jsonName(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return truncateBytes(strings.TrimSpace(text), maxAuthorBytes)
	}
	var object struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(raw, &object); err == nil {
		return truncateBytes(strings.TrimSpace(object.Name), maxAuthorBytes)
	}
	return ""
}

func jsonURL(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return strings.TrimSpace(text)
	}
	var object struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(raw, &object); err == nil {
		return strings.TrimSpace(object.URL)
	}
	return ""
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

func truncateBytes(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return text[:cut]
}

// RepositoryOwnerName parses a GitHub repository reference: a full URL or
// "owner/name".
func RepositoryOwnerName(raw string) (owner, name string, ok bool) {
	match := repositoryRefRe.FindStringSubmatch(strings.TrimSpace(raw))
	if match == nil {
		return "", "", false
	}
	return match[1], match[2], true
}
