// Package lx runs 洛雪音乐 (LX Music) custom source scripts.
//
// A source script is the user's own code: it is pasted or imported in the
// music page, stored in the package's private directory, and executed in an
// isolated JavaScript runtime created per request. It reaches the network
// only through the host's network.outbound proxy, so the same origin rules
// that govern the built-in platforms govern a script — it can dial a host the
// manifest declares or one the user typed into the four 音源接口 settings,
// and nothing else.
package lx

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	// MaxScriptBytes bounds one stored script. The page sends it through one
	// invoke, and the host answers a full store through one host-call line.
	MaxScriptBytes = 96 << 10
	// MaxSources bounds the stored list; every resolve runs one script.
	MaxSources = 8
	// MaxStoreBytes keeps the encoded store inside the host's response line.
	MaxStoreBytes = 192 << 10
	// MaxOrigins bounds the origins shown for one script (only for display
	// and for naming a missing host; the host enforces the real list).
	MaxOrigins = 24
)

// Source is one stored LX source script. Script is never sent to the page:
// the list answer carries Info only.
type Source struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Author      string   `json:"author,omitempty"`
	Version     string   `json:"version,omitempty"`
	Description string   `json:"description,omitempty"`
	Enabled     bool     `json:"enabled"`
	Origins     []string `json:"origins,omitempty"`
	Script      string   `json:"script"`
}

// Info is what the source manager shows: identity, host chips and size.
type Info struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Author      string   `json:"author,omitempty"`
	Version     string   `json:"version,omitempty"`
	Description string   `json:"description,omitempty"`
	Enabled     bool     `json:"enabled"`
	Origins     []string `json:"origins,omitempty"`
	Size        int      `json:"size"`
	Warnings    []string `json:"warnings,omitempty"`
}

// Store is the one file sources.json.
type Store struct {
	Sources []Source `json:"sources"`
}

func (s Store) Infos() []Info {
	infos := make([]Info, 0, len(s.Sources))
	for _, source := range s.Sources {
		infos = append(infos, Info{
			ID: source.ID, Name: source.Name, Author: source.Author,
			Version: source.Version, Description: source.Description,
			Enabled: source.Enabled, Origins: source.Origins,
			Size: len(source.Script), Warnings: headerWarnings(source.Script),
		})
	}
	return infos
}

// ParseJSON reads a store file, dropping rows that can no longer be used
// rather than failing the whole list.
func ParseJSON(data []byte) Store {
	var stored Store
	if err := json.Unmarshal(data, &stored); err != nil {
		return Store{Sources: []Source{}}
	}
	kept := make([]Source, 0, len(stored.Sources))
	seen := make(map[string]bool, len(stored.Sources))
	for _, source := range stored.Sources {
		if len(kept) == MaxSources {
			break
		}
		if !validID(source.ID) || seen[source.ID] {
			continue
		}
		if strings.TrimSpace(source.Name) == "" || strings.TrimSpace(source.Script) == "" ||
			len(source.Script) > MaxScriptBytes {
			continue
		}
		seen[source.ID] = true
		source.Origins = boundedOrigins(source.Origins)
		kept = append(kept, source)
	}
	return Store{Sources: kept}
}

// Encode marshals the store and enforces its one size bound.
func (s Store) Encode() ([]byte, error) {
	data, err := json.Marshal(s)
	if err != nil {
		return nil, errors.New("无法保存音源列表")
	}
	if len(data) > MaxStoreBytes {
		return nil, fmt.Errorf("音源列表过大（最多 %d KB，请删掉不用的音源）", MaxStoreBytes>>10)
	}
	return data, nil
}

// Add inserts or replaces one source. existing keeps the old row's id when
// the page is updating a source; a new script gets a stable id from its
// bytes, so importing the same script twice does not create a second row.
func (s *Store) Add(existing, script string) (Source, error) {
	script = strings.TrimSpace(script)
	if script == "" {
		return Source{}, errors.New("音源脚本为空")
	}
	if len(script) > MaxScriptBytes {
		return Source{}, fmt.Errorf("音源脚本超过 %d KB", MaxScriptBytes>>10)
	}
	if !utf8.ValidString(script) {
		return Source{}, errors.New("音源脚本不是有效的 UTF-8 文本")
	}
	name, author, version, description := metadata(script)
	if name == "" {
		name = "未命名音源"
	}
	source := Source{
		Name: name, Author: author, Version: version, Description: description,
		Origins: origins(script), Script: script, Enabled: true,
	}
	if validID(existing) {
		for index := range s.Sources {
			if s.Sources[index].ID == existing {
				source.ID = existing
				source.Enabled = s.Sources[index].Enabled
				s.Sources[index] = source
				return source, nil
			}
		}
	}
	for _, row := range s.Sources {
		if row.Script == script {
			source.ID = row.ID
			source.Enabled = row.Enabled
			return source, nil
		}
	}
	if len(s.Sources) >= MaxSources {
		return Source{}, fmt.Errorf("最多保存 %d 个音源，请先删掉一个", MaxSources)
	}
	sum := sha256.Sum256([]byte(script))
	source.ID = hex.EncodeToString(sum[:6])
	s.Sources = append(s.Sources, source)
	return source, nil
}

// Remove deletes one source by id.
func (s *Store) Remove(id string) bool {
	for index := range s.Sources {
		if s.Sources[index].ID == id {
			s.Sources = append(s.Sources[:index], s.Sources[index+1:]...)
			return true
		}
	}
	return false
}

// SetEnabled flips one source's switch.
func (s *Store) SetEnabled(id string, enabled bool) bool {
	for index := range s.Sources {
		if s.Sources[index].ID == id {
			s.Sources[index].Enabled = enabled
			return true
		}
	}
	return false
}

// Find returns one stored source by id.
func (s Store) Find(id string) (Source, bool) {
	for _, source := range s.Sources {
		if source.ID == id {
			return source, true
		}
	}
	return Source{}, false
}

// Enabled returns the enabled sources in stored order, oldest first.
func (s Store) Enabled() []Source {
	kept := make([]Source, 0, len(s.Sources))
	for _, source := range s.Sources {
		if source.Enabled {
			kept = append(kept, source)
		}
	}
	return kept
}

func validID(id string) bool {
	if len(id) != 12 {
		return false
	}
	for _, r := range id {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

var (
	tagLine   = regexp.MustCompile(`(?m)^[\s/*]*@(name|author|version|description)\s+(.+?)\s*$`)
	linkURL   = regexp.MustCompile(`https?://[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=%^-]+`)
	headerKey = regexp.MustCompile(`(?i)['"](cookie|referer|origin|authorization|x-[a-z0-9-]+)['"]\s*:`)
)

// metadata reads the LX header comment (@name, @author, @version,
// @description). Only the first few KB are inspected: that is where the
// header lives, and a script must not be able to hide a header deep inside.
func metadata(script string) (name, author, version, description string) {
	head := script
	if len(head) > 8<<10 {
		head = head[:8<<10]
	}
	for _, match := range tagLine.FindAllStringSubmatch(head, -1) {
		value := strings.TrimSpace(match[2])
		value = strings.TrimSuffix(value, "*/")
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		switch strings.ToLower(match[1]) {
		case "name":
			if name == "" {
				name = truncateRunes(value, 60)
			}
		case "author":
			if author == "" {
				author = truncateRunes(value, 40)
			}
		case "version":
			if version == "" {
				version = truncateRunes(value, 40)
			}
		case "description":
			if description == "" {
				description = truncateRunes(value, 160)
			}
		}
	}
	return name, author, version, description
}

// origins extracts the HTTP(S) origins a script mentions. It is display
// material and a preflight hint — the host proxy still compares every real
// request against the declared and configured list.
func origins(script string) []string {
	seen := make(map[string]bool)
	list := make([]string, 0, 8)
	for _, match := range linkURL.FindAllString(script, -1) {
		match = strings.TrimRight(match, ".,;:!)]}'\"")
		parsed, err := url.Parse(match)
		if err != nil || parsed.Hostname() == "" {
			continue
		}
		origin := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
		if seen[origin] {
			continue
		}
		seen[origin] = true
		list = append(list, origin)
		if len(list) == MaxOrigins {
			break
		}
	}
	sort.Strings(list)
	return list
}

func boundedOrigins(list []string) []string {
	kept := make([]string, 0, MaxOrigins)
	seen := make(map[string]bool)
	for _, origin := range list {
		if len(kept) == MaxOrigins {
			break
		}
		parsed, err := url.Parse(strings.TrimSpace(origin))
		if err != nil || parsed.Hostname() == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
			continue
		}
		value := strings.ToLower(parsed.Scheme) + "://" + strings.ToLower(parsed.Host)
		if seen[value] {
			continue
		}
		seen[value] = true
		kept = append(kept, value)
	}
	return kept
}

// headerWarnings names request headers the script sets but the host proxy
// will not forward. It is advisory: the page shows it at save time, and a
// failed resolve repeats it, because a script that needs a cookie or a
// Referer simply cannot work inside the host's allowlist.
func headerWarnings(script string) []string {
	seen := make(map[string]bool)
	names := make([]string, 0, 4)
	for _, match := range headerKey.FindAllStringSubmatch(script, -1) {
		name := strings.ToLower(match[1])
		if seen[name] {
			continue
		}
		seen[name] = true
		names = append(names, name)
		if len(names) == 5 {
			break
		}
	}
	if len(names) == 0 {
		return nil
	}
	return []string{"脚本会发送宿主不支持的请求头：" + strings.Join(names, "、") + "，相关平台可能取址失败"}
}

func truncateRunes(value string, limit int) string {
	if utf8.RuneCountInString(value) <= limit {
		return value
	}
	runes := []rune(value)
	return string(runes[:limit])
}
