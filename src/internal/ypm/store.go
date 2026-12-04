package ypm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Storage is the package's private key-value store, as the host exposes it.
type Storage interface {
	Read(ctx context.Context, key string) ([]byte, error)
	Write(ctx context.Context, key string, data []byte) error
	// ErrMissingKey reports the sentinel a read uses for a key that has never
	// been written.
	Missing(err error) bool
}

// storeKey is the one file the installed plugins live in. The whole set is
// small (a music plugin is a few files of JavaScript), and keeping it in one
// key means listing the page costs one host call instead of one per plugin.
const storeKey = "plugins.json"

const (
	// maxStoreBytes bounds the whole set; the host's per-file ceiling is much
	// higher, but a plugin browser has no business holding a library.
	maxStoreBytes = 4 << 20
	// maxFiles and maxFileBytes bound one package.
	maxFiles     = 16
	maxFileBytes = 256 << 10
	// maxStateBytes bounds one plugin's own storage.
	maxStateBytes = 256 << 10
	maxValueBytes = 200
)

// Record is one installed plugin: its manifest, the files it ships, the
// settings the user typed and the storage the plugin itself wrote.
type Record struct {
	// ManifestJSON is the plugin.json exactly as it was downloaded. The parsed
	// Manifest is derived, so a later fix to the parser never silently changes
	// what a stored plugin declares.
	ManifestJSON string                     `json:"manifestJson"`
	Source       string                     `json:"source,omitempty"`
	Stars        int                        `json:"stars,omitempty"`
	InstalledAt  int64                      `json:"installedAt,omitempty"`
	Enabled      bool                       `json:"enabled"`
	Files        map[string]string          `json:"files,omitempty"`
	Values       map[string]string          `json:"values,omitempty"`
	State        map[string]json.RawMessage `json:"state,omitempty"`
}

type storeFile struct {
	Plugins []*Record `json:"plugins"`
}

// Store is the in-memory view of one invocation's plugins.
type Store struct {
	storage Storage
	records map[string]*Record
	order   []string
	errors  map[string]string
	dirty   bool
}

// Load reads the plugin set. A missing key is an empty store, not an error.
func Load(ctx context.Context, storage Storage) (*Store, error) {
	store := &Store{
		storage: storage,
		records: make(map[string]*Record),
		errors:  make(map[string]string),
	}
	data, err := storage.Read(ctx, storeKey)
	if err != nil {
		if storage.Missing(err) {
			return store, nil
		}
		return nil, err
	}
	if len(data) > maxStoreBytes {
		return nil, errors.New("插件列表超过大小上限")
	}
	var file storeFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, errors.New("插件列表已损坏，无法读取")
	}
	for _, record := range file.Plugins {
		if record == nil {
			continue
		}
		manifest, err := ParseManifest([]byte(record.ManifestJSON))
		if err != nil {
			continue
		}
		store.records[manifest.ID] = record
		store.order = append(store.order, manifest.ID)
	}
	sort.Strings(store.order)
	return store, nil
}

// Save writes the set when anything changed. An unchanged page visit costs no
// host call.
func (s *Store) Save(ctx context.Context) error {
	if !s.dirty {
		return nil
	}
	file := storeFile{Plugins: make([]*Record, 0, len(s.order))}
	for _, id := range s.order {
		file.Plugins = append(file.Plugins, s.records[id])
	}
	data, err := json.Marshal(file)
	if err != nil {
		return errors.New("无法编码插件列表")
	}
	if len(data) > maxStoreBytes {
		return errors.New("插件列表超过大小上限")
	}
	if err := s.storage.Write(ctx, storeKey, data); err != nil {
		return err
	}
	s.dirty = false
	return nil
}

// Manifest returns the parsed manifest of one installed plugin.
func (s *Store) Manifest(id string) (Manifest, bool) {
	record, ok := s.records[id]
	if !ok {
		return Manifest{}, false
	}
	manifest, err := ParseManifest([]byte(record.ManifestJSON))
	return manifest, err == nil
}

// Record returns the stored record, so a caller can inspect files and values.
func (s *Store) Record(id string) (*Record, bool) {
	record, ok := s.records[id]
	return record, ok
}

// Records returns every stored record in id order, for callers that compare
// them with what GitHub lists.
func (s *Store) Records() []*Record {
	out := make([]*Record, 0, len(s.order))
	for _, id := range s.order {
		out = append(out, s.records[id])
	}
	return out
}

// Enabled returns the enabled plugins in name order.
func (s *Store) Enabled() []Manifest {
	out := make([]Manifest, 0, len(s.order))
	for _, id := range s.order {
		record := s.records[id]
		if !record.Enabled {
			continue
		}
		if manifest, ok := s.Manifest(id); ok {
			out = append(out, manifest)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Install adds or replaces one package. Replacing the same id keeps the
// settings and storage the user and the plugin already have, because a
// plugin update must not log the user out or lose their cache.
func (s *Store) Install(record *Record) (Manifest, error) {
	manifest, err := ParseManifest([]byte(record.ManifestJSON))
	if err != nil {
		return Manifest{}, err
	}
	if len(record.Files) == 0 || len(record.Files) > maxFiles {
		return Manifest{}, fmt.Errorf("插件文件数量应为 1–%d 个", maxFiles)
	}
	total := 0
	for path, source := range record.Files {
		if err := validModulePath(path); err != nil {
			return Manifest{}, fmt.Errorf("插件文件 %q 无效：%w", path, err)
		}
		if len(source) > maxFileBytes {
			return Manifest{}, fmt.Errorf("插件文件 %q 超过 256 KiB 上限", path)
		}
		total += len(source)
	}
	if total > maxStoreBytes/2 {
		return Manifest{}, errors.New("插件文件总大小超过上限")
	}
	if _, ok := record.Files[manifest.Main]; !ok {
		return Manifest{}, fmt.Errorf("插件入口 %q 不在文件列表中", manifest.Main)
	}
	if existing, ok := s.records[manifest.ID]; ok {
		if record.Values == nil {
			record.Values = existing.Values
		}
		if record.State == nil {
			record.State = existing.State
		}
	} else {
		s.order = append(s.order, manifest.ID)
		sort.Strings(s.order)
	}
	if record.Enabled {
		// Installing one plugin does not switch the others off.
	} else if _, ok := s.records[manifest.ID]; !ok {
		record.Enabled = true
	}
	if record.InstalledAt == 0 {
		record.InstalledAt = time.Now().UnixMilli()
	}
	delete(s.errors, manifest.ID)
	s.records[manifest.ID] = record
	s.dirty = true
	return manifest, nil
}

// Remove forgets one plugin, including the storage it wrote.
func (s *Store) Remove(id string) bool {
	if _, ok := s.records[id]; !ok {
		return false
	}
	delete(s.records, id)
	for index, known := range s.order {
		if known == id {
			s.order = append(s.order[:index], s.order[index+1:]...)
			break
		}
	}
	s.dirty = true
	return true
}

// SetEnabled flips one plugin's switch.
func (s *Store) SetEnabled(id string, enabled bool) bool {
	record, ok := s.records[id]
	if !ok {
		return false
	}
	if record.Enabled != enabled {
		record.Enabled = enabled
		s.dirty = true
	}
	return true
}

// SetValues stores the settings form. Only keys the manifest declares are
// accepted, and every value is trimmed to the host's own string ceiling.
func (s *Store) SetValues(id string, values map[string]string) error {
	record, ok := s.records[id]
	if !ok {
		return errors.New("插件未安装")
	}
	manifest, ok := s.Manifest(id)
	if !ok {
		return errors.New("插件 manifest 无法读取")
	}
	known := make(map[string]bool, len(manifest.Settings))
	for _, setting := range manifest.Settings {
		known[setting.Key] = true
	}
	next := make(map[string]string, len(values))
	for key, value := range values {
		if !known[key] {
			return fmt.Errorf("插件没有设置项 %q", key)
		}
		value = strings.TrimSpace(value)
		if len(value) > maxValueBytes {
			return fmt.Errorf("设置「%s」超过 %d 字节", key, maxValueBytes)
		}
		next[key] = value
	}
	record.Values = next
	s.dirty = true
	return nil
}

// SetState stores the plugin's own key-value data after one run. The caller
// gets the same map back so it can hand it to the next invocation.
func (s *Store) SetState(id string, state map[string]json.RawMessage) error {
	record, ok := s.records[id]
	if !ok {
		return errors.New("插件未安装")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return errors.New("无法编码插件数据")
	}
	if len(data) > maxStateBytes {
		return errors.New("插件数据超过 256 KiB 上限")
	}
	record.State = state
	s.dirty = true
	return nil
}

// MarkBroken records why a stored plugin cannot run, for the page to show in
// place of an install that silently stops working.
func (s *Store) MarkBroken(id, reason string) {
	s.errors[id] = reason
}

// BrokenReason reports the recorded load failure, if any.
func (s *Store) BrokenReason(id string) string {
	return s.errors[id]
}

// Info is one installed-plugin card for the page.
type Info struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Version     string            `json:"version,omitempty"`
	Description string            `json:"description,omitempty"`
	Author      string            `json:"author,omitempty"`
	Source      string            `json:"source,omitempty"`
	Stars       int               `json:"stars,omitempty"`
	Enabled     bool              `json:"enabled"`
	InstalledAt int64             `json:"installedAt,omitempty"`
	Settings    []Setting         `json:"settings,omitempty"`
	Values      map[string]string `json:"values,omitempty"`
	Hosts       []string          `json:"hosts,omitempty"`
	Missing     []string          `json:"missing,omitempty"`
	Error       string            `json:"error,omitempty"`
}

// Infos renders every installed plugin for the page, resolving each one's
// destinations so the card can name the settings still to fill.
func (s *Store) Infos() []Info {
	infos := make([]Info, 0, len(s.order))
	for _, id := range s.order {
		record := s.records[id]
		manifest, ok := s.Manifest(id)
		if !ok {
			continue
		}
		values := record.Values
		if values == nil {
			values = map[string]string{}
		}
		hosts, missing, err := manifest.Hosts(values)
		info := Info{
			ID: manifest.ID, Name: manifest.Name, Version: manifest.Version,
			Description: manifest.Description, Author: manifest.Author,
			Source: record.Source, Stars: record.Stars, Enabled: record.Enabled,
			InstalledAt: record.InstalledAt, Settings: manifest.Settings,
			Values: values, Hosts: hosts, Missing: missing,
			Error: s.errors[id],
		}
		if err != nil {
			info.Error = err.Error()
		}
		infos = append(infos, info)
	}
	return infos
}
