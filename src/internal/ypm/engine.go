package ypm

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"runtime"
	"strings"
	"time"

	quickjs "github.com/go-quickjs/go-quickjs"
	"github.com/go-quickjs/go-quickjs/stdlib"

	"github.com/mypaste/com.mypaste.music/src/internal/host"
)

// Engine runs one plugin invocation in its own JavaScript runtime, with the
// network going through the host proxy and nothing else reachable.
type Engine struct {
	// Client is this invocation's host connection.
	Client *host.Client
	// Timeout bounds the whole run, fetch included.
	Timeout time.Duration
}

// Invocation is everything one plugin needs for one call.
type Invocation struct {
	Manifest Manifest
	Files    map[string]string
	Values   map[string]string
	State    map[string]json.RawMessage
	// Hosts are the destinations the manifest resolved for this plugin.
	Hosts []string
}

// Result is what one call produced.
type Result struct {
	// Value is the JSON the exported function answered with.
	Value json.RawMessage
	// State is the plugin's storage after the call, ready to be persisted.
	State map[string]json.RawMessage
}

const (
	maxResultBytes   = 1 << 20
	maxFetchBody     = 256 << 10
	maxFetchResponse = 1 << 20
	maxStorageValue  = 64 << 10
)

// Run calls one export of the plugin and returns its JSON value.
func (e *Engine) Run(ctx context.Context, inv Invocation, export string, args any) (Result, error) {
	if e.Client == nil {
		return Result{}, errors.New("没有宿主连接")
	}
	if _, ok := inv.Files[inv.Manifest.Main]; !ok {
		return Result{}, fmt.Errorf("插件入口 %s 不在安装的文件里", inv.Manifest.Main)
	}
	argsJSON, err := json.Marshal(args)
	if err != nil {
		return Result{}, errors.New("无法编码插件参数")
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	rt := quickjs.New()
	defer rt.Close()
	loop := stdlib.NewLoop(rt)
	state := make(map[string]json.RawMessage, len(inv.State))
	for key, value := range inv.State {
		state[key] = value
	}
	transport := &hostTransport{client: e.Client, hosts: inv.Hosts}
	if err := stdlib.Install(rt, stdlib.Config{
		Stdout: io.Discard,
		Stderr: io.Discard,
		Loop:   loop,
		Fetch: &stdlib.Fetch{
			Loop:   loop,
			Client: &http.Client{Transport: transport, Timeout: 10 * time.Second},
			Allow: func(request *http.Request) error {
				return hostAllowed(request.URL, inv.Hosts)
			},
			MaxBodyBytes: maxFetchResponse,
		},
	}); err != nil {
		return Result{}, errors.New("无法初始化插件运行时")
	}
	values := inv.Values
	if values == nil {
		values = map[string]string{}
	}
	if err := rt.Set("host", hostObject(inv, values, state)); err != nil {
		return Result{}, errors.New("无法初始化插件接口")
	}
	rt.SetModuleLoader(moduleLoader(inv.Files))
	namespace, err := rt.EvalModule(inv.Manifest.Main, inv.Files[inv.Manifest.Main])
	if err != nil {
		return Result{}, fmt.Errorf("插件加载失败：%s", scriptMessage(err))
	}
	if err := rt.Set("__mpNamespace", namespace); err != nil {
		return Result{}, errors.New("无法读取插件导出")
	}
	if err := rt.Set("__mpArgsJSON", string(argsJSON)); err != nil {
		return Result{}, errors.New("无法传递插件参数")
	}
	if err := rt.Set("__mpExport", export); err != nil {
		return Result{}, errors.New("无法传递插件入口")
	}
	done := make(chan struct{})
	finished := false
	if err := rt.Set("__mpFinish", func() {
		if !finished {
			finished = true
			close(done)
		}
	}); err != nil {
		return Result{}, errors.New("无法初始化插件回调")
	}
	if _, err := rt.Eval(invokeScript); err != nil {
		return Result{}, fmt.Errorf("插件调用失败：%s", scriptMessage(err))
	}
	if err := loop.RunUntil(ctx, done); err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return Result{}, errors.New("插件响应超时")
		}
		return Result{}, fmt.Errorf("插件运行失败：%s", scriptMessage(err))
	}
	errorText := ""
	if value, err := rt.Eval("String(globalThis.__mpError || '')"); err == nil {
		errorText = value.String()
	}
	if errorText != "" {
		return Result{}, fmt.Errorf("插件报告错误：%s", truncateRunes(errorText, 300))
	}
	resultText := "null"
	if value, err := rt.Eval("String(globalThis.__mpResultJSON ?? 'null')"); err == nil {
		resultText = value.String()
	}
	if len(resultText) > maxResultBytes {
		return Result{}, errors.New("插件结果超过 1 MiB 上限")
	}
	if !json.Valid([]byte(resultText)) {
		return Result{}, errors.New("插件结果不是有效的 JSON")
	}
	return Result{Value: json.RawMessage(resultText), State: state}, nil
}

const invokeScript = `(async () => {
  try {
    const fn = globalThis.__mpNamespace[String(globalThis.__mpExport)];
    if (typeof fn !== "function") {
      throw new Error("这个插件没有提供 " + globalThis.__mpExport);
    }
    const args = JSON.parse(String(globalThis.__mpArgsJSON || "{}"));
    const value = await fn(args);
    globalThis.__mpResultJSON = JSON.stringify(value === undefined ? null : value);
  } catch (error) {
    // fetch reports every failure as "fetch failed" and keeps the reason on
    // cause; without it a refused host reads as a network outage.
    let text = String((error && error.stack) || error);
    let cause = error && error.cause;
    for (let depth = 0; cause && depth < 3; depth++) {
      text += "\n原因：" + String((cause && (cause.message || cause.stack)) || cause);
      cause = cause.cause;
    }
    globalThis.__mpError = text;
  }
  globalThis.__mpFinish();
})();`

// moduleLoader serves the plugin's stored files. Only relative imports inside
// the package resolve; anything else is refused, because a bare specifier
// would need node_modules the package does not ship.
func moduleLoader(files map[string]string) func(specifier, referrer string) (string, string, error) {
	return func(specifier, referrer string) (string, string, error) {
		if specifier == "" {
			return "", "", errors.New("插件引用了空的模块名")
		}
		if !strings.HasPrefix(specifier, "./") && !strings.HasPrefix(specifier, "../") {
			return "", "", fmt.Errorf("插件引用了包外模块 %q，这里不支持", specifier)
		}
		base := path.Dir(referrer)
		resolved := path.Clean(path.Join(base, specifier))
		if strings.HasPrefix(resolved, "..") {
			return "", "", errors.New("插件引用了包外文件")
		}
		if source, ok := files[resolved]; ok {
			return source, resolved, nil
		}
		for _, suffix := range []string{".js", ".mjs"} {
			if source, ok := files[resolved+suffix]; ok {
				return source, resolved + suffix, nil
			}
		}
		return "", "", fmt.Errorf("插件缺少模块 %s", resolved)
	}
}

// hostObject is the `host` global of the YesPlayMusic plugin protocol: a
// package's own storage, the settings the user typed, a hash, and the machine.
// The file and sign-in APIs have no equivalent here and are absent, so a
// plugin that reaches for them fails instead of writing somewhere unexpected.
func hostObject(inv Invocation, values map[string]string, state map[string]json.RawMessage) map[string]any {
	storage := map[string]any{
		"get": func(key string) any {
			raw, ok := state[key]
			if !ok {
				return nil
			}
			var value any
			if err := json.Unmarshal(raw, &value); err != nil {
				return nil
			}
			return value
		},
		"set": func(key string, value any) {
			if len(key) == 0 || len(key) > 128 {
				return
			}
			raw, err := json.Marshal(value)
			if err != nil || len(raw) > maxStorageValue {
				return
			}
			state[key] = raw
		},
		"remove": func(key string) {
			delete(state, key)
		},
		"keys": func() []string {
			keys := make([]string, 0, len(state))
			for key := range state {
				keys = append(keys, key)
			}
			return keys
		},
	}
	return map[string]any{
		"storage":  storage,
		"setting":  func(key string) any { return values[key] },
		"settings": values,
		"crypto": map[string]any{
			"md5": func(text string) string {
				sum := md5.Sum([]byte(text))
				return hex.EncodeToString(sum[:])
			},
		},
		"platform": platformName(),
		"arch":     archName(),
		"pid":      os.Getpid(),
	}
}

func platformName() string {
	switch runtime.GOOS {
	case "windows":
		return "win32"
	case "darwin":
		return "darwin"
	default:
		return "linux"
	}
}

func archName() string {
	switch runtime.GOARCH {
	case "amd64":
		return "x64"
	case "386":
		return "ia32"
	case "arm64":
		return "arm64"
	default:
		return runtime.GOARCH
	}
}

func scriptMessage(err error) string {
	if err == nil {
		return ""
	}
	text := strings.TrimSpace(err.Error())
	if text == "" {
		return "未知错误"
	}
	return truncateRunes(text, 300)
}

// hostTransport turns the standard fetch API into host proxy calls. Every
// request names the plugin's destinations, so the host can check them without
// knowing anything about YesPlayMusic.
type hostTransport struct {
	client *host.Client
	hosts  []string
}

func (t *hostTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	if request == nil || request.URL == nil {
		return nil, errors.New("请求地址无效")
	}
	if err := hostAllowed(request.URL, t.hosts); err != nil {
		return nil, err
	}
	headers := make(map[string]string, len(request.Header))
	for name, values := range request.Header {
		if len(values) == 0 {
			continue
		}
		if strings.EqualFold(name, "Cookie") {
			headers[name] = strings.Join(values, "; ")
			continue
		}
		headers[name] = strings.Join(values, ", ")
	}
	body := ""
	if request.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(request.Body, maxFetchBody+1))
		if err != nil {
			return nil, errors.New("无法读取请求体")
		}
		if len(raw) > maxFetchBody {
			return nil, errors.New("请求体超过 256 KiB 上限")
		}
		body = string(raw)
	}
	answer, err := t.client.Network(request.Context(), host.NetworkRequest{
		URL:     request.URL.String(),
		Method:  request.Method,
		Headers: headers,
		Body:    body,
		Hosts:   t.hosts,
	})
	if err != nil {
		return nil, err
	}
	header := make(http.Header, 2)
	if answer.ContentType != "" {
		header.Set("Content-Type", answer.ContentType)
	}
	header.Set("Content-Length", fmt.Sprint(len(answer.Body)))
	return &http.Response{
		Status:        fmt.Sprintf("%d %s", answer.Status, http.StatusText(answer.Status)),
		StatusCode:    answer.Status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        header,
		Body:          io.NopCloser(strings.NewReader(answer.Body)),
		ContentLength: int64(len(answer.Body)),
		Request:       request,
	}, nil
}
