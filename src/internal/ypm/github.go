package ypm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"
)

// This file is the plugin browser. It reads GitHub through the host proxy like
// everything else here: search by topic, the file tree of one repository, and
// the raw files of one package. No call goes anywhere the extension's manifest
// does not already name (api.github.com, raw.githubusercontent.com).

const (
	githubAPI = "https://api.github.com"
	githubRaw = "https://raw.githubusercontent.com"
	topicTag  = "yesplaymusic-plugin"

	searchPageSize = 20
	maxSearchBody  = 512 << 10
	maxTreeBody    = 2 << 20
	maxPackageFile = 256 << 10
	// maxPackageJS bounds the modules downloaded per package so the whole
	// inspection (repo, tree, manifest, modules) fits one invocation's host
	// call budget together with the storage read and write.
	maxPackageJS = 8
)

// GitHub is one invocation's read-only GitHub client.
type GitHub struct {
	Fetch     func(ctx context.Context, request NetworkRequest) (NetworkResponse, error)
	UserAgent string
}

// NetworkRequest is one proxied request, mirroring the host's shape.
type NetworkRequest struct {
	URL     string            `json:"url"`
	Method  string            `json:"method,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    string            `json:"body,omitempty"`
	Hosts   []string          `json:"hosts,omitempty"`
}

// NetworkResponse is the host proxy's answer.
type NetworkResponse struct {
	Status      int    `json:"status"`
	ContentType string `json:"contentType,omitempty"`
	Body        string `json:"body,omitempty"`
}

// Repo is one repository card.
type Repo struct {
	Owner       string `json:"owner"`
	Name        string `json:"name"`
	FullName    string `json:"fullName"`
	Description string `json:"description,omitempty"`
	Stars       int    `json:"stars"`
	Branch      string `json:"branch,omitempty"`
	URL         string `json:"url,omitempty"`
	UpdatedAt   string `json:"updatedAt,omitempty"`
	Archived    bool   `json:"archived,omitempty"`
	// Installed is the version already on this machine from this repository,
	// filled by the caller; empty means it is not installed.
	Installed string `json:"installed,omitempty"`
}

// RepoRef is one repository, optionally one folder inside it.
type RepoRef struct {
	Owner  string
	Name   string
	Branch string
	Dir    string
}

// Package is one plugin ready to install.
type Package struct {
	Manifest     Manifest
	ManifestJSON string
	Files        map[string]string
	Repo         Repo
}

// ParseRepoInput accepts what a user pastes: a repository URL, "owner/name",
// or a repository URL with a /tree/<branch>/<dir> tail. The topic URL means
// "browse the topic", and returns browse=true with an empty reference.
func ParseRepoInput(raw string) (ref RepoRef, browse bool, err error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return RepoRef{}, false, errors.New("请填写 GitHub 仓库地址")
	}
	if strings.HasPrefix(value, "https://github.com/topics/") ||
		strings.HasPrefix(value, "github.com/topics/") {
		return RepoRef{}, true, nil
	}
	if strings.HasPrefix(value, "github.com/") {
		value = "https://" + value
	}
	if owner, name, ok := RepositoryOwnerName(value); ok {
		return RepoRef{Owner: owner, Name: name}, false, nil
	}
	parsed, parseErr := url.Parse(value)
	if parseErr != nil || !strings.EqualFold(parsed.Hostname(), "github.com") {
		return RepoRef{}, false, errors.New("只支持 github.com 上的仓库地址")
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) < 2 {
		return RepoRef{}, false, errors.New("地址里没有仓库名")
	}
	ref = RepoRef{Owner: parts[0], Name: strings.TrimSuffix(parts[1], ".git")}
	if len(parts) >= 4 && (parts[2] == "tree" || parts[2] == "blob") {
		ref.Branch = parts[3]
		if len(parts) > 4 {
			ref.Dir = strings.Join(parts[4:], "/")
		}
	}
	if parts[0] == "" || ref.Name == "" {
		return RepoRef{}, false, errors.New("仓库地址无效")
	}
	return ref, false, nil
}

type searchResponse struct {
	TotalCount int `json:"total_count"`
	Items      []struct {
		FullName        string `json:"full_name"`
		Name            string `json:"name"`
		Description     string `json:"description"`
		StargazersCount int    `json:"stargazers_count"`
		DefaultBranch   string `json:"default_branch"`
		HTMLURL         string `json:"html_url"`
		UpdatedAt       string `json:"pushed_at"`
		Archived        bool   `json:"archived"`
		Owner           struct {
			Login string `json:"login"`
		} `json:"owner"`
	} `json:"items"`
}

// Search lists repositories tagged with the YesPlayMusic plugin topic, most
// starred first. One host call per page.
func (g *GitHub) Search(ctx context.Context, page int) (repos []Repo, more bool, err error) {
	if page < 1 {
		page = 1
	}
	target := githubAPI + "/search/repositories?q=topic:" + topicTag +
		"&sort=stars&order=desc&per_page=" + strconv.Itoa(searchPageSize) +
		"&page=" + strconv.Itoa(page)
	body, status, err := g.get(ctx, target, maxSearchBody)
	if err != nil {
		return nil, false, err
	}
	if status != 200 {
		return nil, false, githubStatusError(status, body)
	}
	var answer searchResponse
	if err := json.Unmarshal(body, &answer); err != nil {
		return nil, false, errors.New("GitHub 的搜索结果无法读取")
	}
	repos = make([]Repo, 0, len(answer.Items))
	for _, item := range answer.Items {
		repo := Repo{
			Owner: item.Owner.Login, Name: item.Name, FullName: item.FullName,
			Description: truncateRunes(strings.TrimSpace(item.Description), 160),
			Stars:       item.StargazersCount, Branch: item.DefaultBranch,
			URL: item.HTMLURL, UpdatedAt: item.UpdatedAt, Archived: item.Archived,
		}
		repos = append(repos, repo)
	}
	return repos, page*searchPageSize < answer.TotalCount, nil
}

type treeResponse struct {
	SHA       string `json:"sha"`
	Truncated bool   `json:"truncated"`
	Tree      []struct {
		Path string `json:"path"`
		Type string `json:"type"`
		Size int    `json:"size"`
	} `json:"tree"`
}

// Inspect downloads one plugin package: its file tree, plugin.json and the
// JavaScript modules it ships. At most three calls for the listing plus one
// per module, which stays inside the host's per-invocation budget.
func (g *GitHub) Inspect(ctx context.Context, ref RepoRef) (Package, error) {
	if ref.Owner == "" || ref.Name == "" {
		return Package{}, errors.New("仓库地址无效")
	}
	repo := Repo{Owner: ref.Owner, Name: ref.Name, FullName: ref.Owner + "/" + ref.Name}
	if ref.Branch == "" {
		metaBody, status, err := g.get(ctx, githubAPI+"/repos/"+ref.Owner+"/"+ref.Name, 256<<10)
		if err != nil {
			return Package{}, err
		}
		if status != 200 {
			return Package{}, githubStatusError(status, metaBody)
		}
		var meta struct {
			DefaultBranch   string `json:"default_branch"`
			Description     string `json:"description"`
			StargazersCount int    `json:"stargazers_count"`
			HTMLURL         string `json:"html_url"`
		}
		if err := json.Unmarshal(metaBody, &meta); err != nil {
			return Package{}, errors.New("仓库信息无法读取")
		}
		ref.Branch = meta.DefaultBranch
		repo.Branch = meta.DefaultBranch
		repo.Description = truncateRunes(strings.TrimSpace(meta.Description), 160)
		repo.Stars = meta.StargazersCount
		repo.URL = meta.HTMLURL
	}
	treeURL := githubAPI + "/repos/" + ref.Owner + "/" + ref.Name +
		"/git/trees/" + url.PathEscape(ref.Branch) + "?recursive=1"
	treeBody, status, err := g.get(ctx, treeURL, maxTreeBody)
	if err != nil {
		return Package{}, err
	}
	if status != 200 {
		return Package{}, githubStatusError(status, treeBody)
	}
	var tree treeResponse
	if err := json.Unmarshal(treeBody, &tree); err != nil {
		return Package{}, errors.New("仓库文件列表无法读取")
	}
	if tree.Truncated {
		return Package{}, errors.New("仓库文件过多，GitHub 没有给出完整列表")
	}
	prefix := strings.Trim(ref.Dir, "/")
	if prefix != "" {
		prefix += "/"
	}
	manifestPath := prefix + "plugin.json"
	found := false
	for _, entry := range tree.Tree {
		if entry.Type == "blob" && entry.Path == manifestPath {
			found = true
			break
		}
	}
	if !found {
		return Package{}, fmt.Errorf("仓库里没有 %s，这不是一个 YesPlayMusic 插件仓库", manifestPath)
	}
	rawBase := githubRaw + "/" + ref.Owner + "/" + ref.Name + "/" + tree.SHA + "/"
	manifestBody, status, err := g.raw(ctx, rawBase+manifestPath)
	if err != nil {
		return Package{}, err
	}
	if status != 200 {
		return Package{}, githubStatusError(status, manifestBody)
	}
	manifest, err := ParseManifest(manifestBody)
	if err != nil {
		return Package{}, err
	}
	mainPath := prefix + manifest.Main
	files := make(map[string]string, 1)
	for _, entry := range tree.Tree {
		if entry.Type != "blob" || !strings.HasPrefix(entry.Path, prefix) {
			continue
		}
		relative := strings.TrimPrefix(entry.Path, prefix)
		if !isModuleFile(relative) || entry.Size > maxPackageFile {
			continue
		}
		if entry.Path == mainPath {
			// The entry is downloaded first so a package that is too large
			// still fails with "the entry is missing" instead of half a
			// plugin; the loop below skips it.
			continue
		}
		if len(files) >= maxPackageJS {
			continue
		}
		body, status, err := g.raw(ctx, rawBase+entry.Path)
		if err != nil {
			return Package{}, err
		}
		if status != 200 {
			return Package{}, githubStatusError(status, body)
		}
		source, err := textSource(body)
		if err != nil {
			return Package{}, fmt.Errorf("%s：%w", relative, err)
		}
		files[relative] = source
	}
	entryBody, status, err := g.raw(ctx, rawBase+mainPath)
	if err != nil {
		return Package{}, err
	}
	if status != 200 {
		return Package{}, fmt.Errorf("插件入口 %s 下载失败：%w", manifest.Main, githubStatusError(status, entryBody))
	}
	source, err := textSource(entryBody)
	if err != nil {
		return Package{}, fmt.Errorf("%s：%w", manifest.Main, err)
	}
	files[manifest.Main] = source
	repo.Branch = ref.Branch
	return Package{
		Manifest: manifest, ManifestJSON: string(manifestBody),
		Files: files, Repo: repo,
	}, nil
}

func isModuleFile(path string) bool {
	if path == "" || strings.HasPrefix(path, ".") || strings.Contains(path, "/.") ||
		strings.Contains(path, "node_modules/") {
		return false
	}
	if strings.Count(path, "/") > 4 {
		return false
	}
	return strings.HasSuffix(path, ".js") || strings.HasSuffix(path, ".mjs")
}

func textSource(body []byte) (string, error) {
	if len(body) > maxPackageFile {
		return "", errors.New("文件超过 256 KiB 上限")
	}
	if !utf8.Valid(body) {
		return "", errors.New("文件不是 UTF-8 文本")
	}
	return string(body), nil
}

func (g *GitHub) get(ctx context.Context, target string, limit int) ([]byte, int, error) {
	request := NetworkRequest{
		URL: target,
		Headers: map[string]string{
			"Accept":     "application/vnd.github+json",
			"User-Agent": g.userAgent(),
		},
	}
	return g.send(ctx, request, limit)
}

func (g *GitHub) raw(ctx context.Context, target string) ([]byte, int, error) {
	request := NetworkRequest{
		URL:     target,
		Headers: map[string]string{"User-Agent": g.userAgent()},
	}
	return g.send(ctx, request, maxPackageFile+1)
}

func (g *GitHub) send(ctx context.Context, request NetworkRequest, limit int) ([]byte, int, error) {
	if g.Fetch == nil {
		return nil, 0, errors.New("网络不可用")
	}
	response, err := g.Fetch(ctx, request)
	if err != nil {
		return nil, 0, err
	}
	body := []byte(response.Body)
	if len(body) > limit {
		return nil, response.Status, errors.New("GitHub 的响应超过大小上限")
	}
	return body, response.Status, nil
}

func (g *GitHub) userAgent() string {
	if strings.TrimSpace(g.UserAgent) == "" {
		return "MyPaste-Music"
	}
	return g.UserAgent
}

// githubStatusError turns the API's status into a sentence a person can act
// on. GitHub puts its reason in the JSON body for rate limits.
func githubStatusError(status int, body []byte) error {
	switch status {
	case 403, 429:
		var answer struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(body, &answer)
		if strings.Contains(strings.ToLower(answer.Message), "rate limit") {
			return errors.New("GitHub 接口的匿名次数已用完，请稍后再试")
		}
		return errors.New("GitHub 拒绝了这次请求（可能是访问过于频繁）")
	case 404:
		return errors.New("GitHub 上找不到这个仓库或分支")
	}
	return fmt.Errorf("GitHub 返回了状态 %d", status)
}
