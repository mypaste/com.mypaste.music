package lx

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-quickjs/go-quickjs"
)

// Fetcher performs one request through the host proxy. Headers are limited
// to the ones the host forwards (accept and content-type).
type Fetcher func(ctx context.Context, method, target string, body []byte, headers map[string]string) (status int, contentType string, data []byte, err error)

// Engine runs one source script. Allowed is the canonical origin list the
// host proxy will accept for this invocation; a request to anything else is
// refused here with the origin named, before spending a host call.
type Engine struct {
	Fetch   Fetcher
	Allowed []string
}

// MissingHostError names a destination the script wanted but the user has not
// authorized. The page turns it into the exact setting to fill in.
type MissingHostError struct {
	Origin string
}

func (e *MissingHostError) Error() string {
	return "音源需要访问 " + e.Origin + "，但它不在已授权的网络目的地里"
}

// Request is one musicUrl lookup.
type Request struct {
	Script    string
	Platform  string         // LX platform word: wy, tx, kw
	MusicInfo map[string]any // the row as the platform's own API shaped it
	Quality   string         // preferred quality word, e.g. 320k
}

// platformNames maps the LX platform words to Chinese names for errors.
var platformNames = map[string]string{
	"wy": "网易云音乐", "tx": "QQ 音乐", "kw": "酷我音乐",
	"kg": "酷狗音乐", "mg": "咪咕音乐", "local": "本地文件",
}

const (
	memoryLimit  = 64 << 20
	stackSize    = 1 << 20
	maxCallDepth = 2000
	maxFetches   = 14
	maxURLBytes  = 4096
)

// fetchState records the first destination a script asked for that the user
// has not authorized. The closure and the caller share it because the script
// only dials after loadScript has returned.
type fetchState struct {
	missing *MissingHostError
}

// loadScript builds one sandbox, installs the host functions a source script
// may call, and runs the prelude and the script. fetch is the only network
// path; nil refuses every request, which is what the health check uses so it
// can load a script without spending a host call.
func loadScript(ctx context.Context, script string, fetch Fetcher, allowed []string) (*quickjs.Runtime, []string, *fetchState, error) {
	runtime := quickjs.New(
		quickjs.WithMemoryLimit(memoryLimit),
		quickjs.WithStackSize(stackSize),
		quickjs.WithMaxCallDepth(maxCallDepth),
	)
	fetches := 0
	state := &fetchState{}
	runtime.Set("__lxFetch", func(method, target, body, headersJSON string) (string, error) {
		if strings.TrimSpace(target) == "" || len(target) > maxURLBytes {
			return "", errors.New("音源请求的地址无效")
		}
		if fetches >= maxFetches {
			return "", fmt.Errorf("音源请求次数过多（单次最多 %d 次）", maxFetches)
		}
		origin, ok := canonicalOrigin(target)
		if !ok {
			return "", errors.New("音源请求的地址无效")
		}
		if len(allowed) > 0 && !contains(allowed, origin) {
			failure := &MissingHostError{Origin: origin}
			if state.missing == nil {
				state.missing = failure
			}
			return "", failure
		}
		if fetch == nil {
			return "", errors.New("音源检查不发起网络请求")
		}
		fetches++
		headers := map[string]string{}
		if headersJSON != "" && headersJSON != "{}" {
			_ = json.Unmarshal([]byte(headersJSON), &headers)
		}
		status, contentType, data, err := fetch(ctx, strings.ToUpper(strings.TrimSpace(method)), target, []byte(body), headers)
		if err != nil {
			return "", err
		}
		answer, err := json.Marshal(map[string]any{
			"status": status, "contentType": contentType, "body": string(data),
		})
		if err != nil {
			return "", errors.New("无法编码音源请求结果")
		}
		return string(answer), nil
	})
	runtime.Set("__lxMd5", func(value string) string {
		sum := md5.Sum([]byte(value))
		return hex.EncodeToString(sum[:])
	})
	runtime.Set("__lxRandom", func(size int) ([]byte, error) {
		if size < 0 || size > 256 {
			return nil, errors.New("随机字节数无效")
		}
		buf := make([]byte, size)
		if _, err := rand.Read(buf); err != nil {
			return nil, errors.New("无法生成随机字节")
		}
		return buf, nil
	})
	runtime.Set("__lxAes", func(data []byte, mode string, key []byte, iv []byte) ([]byte, error) {
		return aesEncrypt(data, mode, key, iv)
	})
	runtime.Set("__lxRsa", func(data []byte, key string) ([]byte, error) {
		return rsaEncrypt(data, key)
	})
	runtime.Set("__lxInflate", func(data []byte) ([]byte, error) {
		return inflate(data)
	})
	runtime.Set("__lxDeflate", func(data []byte) ([]byte, error) {
		return deflate(data)
	})

	if _, err := runtime.EvalContext(ctx, prelude); err != nil {
		runtime.Close()
		return nil, nil, nil, errors.New("音源环境初始化失败：" + evalMessage(err))
	}
	if _, err := runtime.EvalContext(ctx, script); err != nil {
		runtime.Close()
		return nil, nil, nil, errors.New("音源脚本载入失败：" + evalMessage(err))
	}
	sources, err := initedSources(runtime)
	if err != nil {
		runtime.Close()
		return nil, nil, nil, err
	}
	return runtime, sources, state, nil
}

// Check loads the script in the same sandbox and reports the platforms it
// declares. It spends no host call: a script that asks for the network while
// loading is refused, so that shows up as a load failure.
func (e *Engine) Check(ctx context.Context, script string) ([]string, error) {
	if strings.TrimSpace(script) == "" {
		return nil, errors.New("音源脚本为空")
	}
	runtime, sources, _, err := loadScript(ctx, script, nil, e.Allowed)
	if runtime != nil {
		runtime.Close()
	}
	return sources, err
}

// Resolve executes the script once and returns the playable address.
func (e *Engine) Resolve(ctx context.Context, request Request) (string, []string, error) {
	if e.Fetch == nil {
		return "", nil, errors.New("音源引擎没有网络通道")
	}
	if strings.TrimSpace(request.Script) == "" {
		return "", nil, errors.New("音源脚本为空")
	}
	if request.Quality == "" {
		request.Quality = "320k"
	}
	runtime, sources, state, err := loadScript(ctx, request.Script, e.Fetch, e.Allowed)
	if runtime != nil {
		defer runtime.Close()
	}
	if err != nil {
		return "", sources, err
	}
	if !contains(sources, request.Platform) {
		name := platformNames[request.Platform]
		if name == "" {
			name = request.Platform
		}
		return "", sources, fmt.Errorf("这个音源不支持%s（它支持：%s）", name, strings.Join(sources, "、"))
	}
	payload, err := json.Marshal(map[string]any{
		"source": request.Platform,
		"action": "musicUrl",
		"info": map[string]any{
			"type":      request.Quality,
			"musicInfo": request.MusicInfo,
		},
	})
	if err != nil {
		return "", sources, errors.New("无法编码音源请求")
	}
	literal, _ := json.Marshal(string(payload))
	value, err := runtime.EvalContext(ctx, "__lxCall("+string(literal)+")")
	if err != nil {
		return "", sources, errors.New("音源调用失败：" + evalMessage(err))
	}
	var settled quickjs.Value
	for attempt := 0; attempt < 6; attempt++ {
		settled, err = value.Await(ctx)
		if err == nil {
			break
		}
		if !errors.Is(err, quickjs.ErrNeverSettles) {
			return "", sources, ctxError(ctx, err)
		}
		// The script armed a timer and nothing else can settle its promise.
		// There is no event loop here, so run the timers now; their delay is
		// bounded by the host proxy's own request timeout anyway.
		if _, timerErr := runtime.EvalContext(ctx, "__lxRunTimers()"); timerErr != nil {
			return "", sources, errors.New("音源调用失败：" + evalMessage(timerErr))
		}
	}
	if settled.Kind() == quickjs.KindUndefined {
		return "", sources, errors.New("音源没有返回结果")
	}
	var answer struct {
		OK    bool   `json:"ok"`
		URL   string `json:"url"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(settled.String()), &answer); err != nil {
		return "", sources, errors.New("音源返回了无法识别的内容")
	}
	if !answer.OK {
		if state.missing != nil {
			return "", sources, state.missing
		}
		if answer.Error == "" {
			answer.Error = "音源没有给出播放地址"
		}
		return "", sources, errors.New(answer.Error)
	}
	address := strings.TrimSpace(answer.URL)
	if !strings.HasPrefix(address, "http://") && !strings.HasPrefix(address, "https://") {
		return "", sources, errors.New("音源给出的地址不是 HTTP 地址")
	}
	if len(address) > maxURLBytes {
		return "", sources, errors.New("音源给出的地址过长")
	}
	return address, sources, nil
}

func initedSources(runtime *quickjs.Runtime) ([]string, error) {
	value, err := runtime.Eval(`JSON.stringify(globalThis.__lxInited || null)`)
	if err != nil {
		return nil, errors.New("无法读取音源声明")
	}
	text := value.String()
	if text == "" || text == "null" {
		return nil, errors.New("音源脚本没有声明支持的平台（没有发送 inited 事件）")
	}
	var inited struct {
		Sources map[string]any `json:"sources"`
	}
	if err := json.Unmarshal([]byte(text), &inited); err != nil || len(inited.Sources) == 0 {
		return nil, errors.New("音源脚本的 inited 事件无法识别")
	}
	names := make([]string, 0, len(inited.Sources))
	for name := range inited.Sources {
		names = append(names, name)
	}
	return names, nil
}

func ctxError(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return errors.New("音源脚本执行超时")
	}
	if errors.Is(err, context.Canceled) {
		return errors.New("音源脚本执行已取消")
	}
	return errors.New("音源脚本执行失败：" + evalMessage(err))
}

func evalMessage(err error) string {
	text := strings.TrimSpace(err.Error())
	text = strings.TrimPrefix(text, "Error: ")
	if text == "" {
		return "未知错误"
	}
	return text
}

// canonicalOrigin returns scheme://host[:port] with the scheme's default port
// dropped, matching how the host compares destinations.
func canonicalOrigin(raw string) (string, bool) {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Hostname() == "" {
		return "", false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", false
	}
	port := parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	host := strings.ToLower(parsed.Hostname())
	if port != "" {
		host += ":" + port
	}
	return scheme + "://" + host, true
}

func contains(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}

func aesEncrypt(data []byte, mode string, key, iv []byte) ([]byte, error) {
	lower := strings.ToLower(strings.TrimSpace(mode))
	if !strings.HasPrefix(lower, "aes-") {
		return nil, errors.New("不支持的加密模式：" + mode)
	}
	switch len(key) {
	case 16, 24, 32:
	default:
		return nil, errors.New("AES 密钥长度无效")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("AES 密钥无效")
	}
	padded := pkcs7Pad(data, block.BlockSize())
	if strings.HasSuffix(lower, "-ecb") {
		out := make([]byte, len(padded))
		for offset := 0; offset < len(padded); offset += block.BlockSize() {
			block.Encrypt(out[offset:offset+block.BlockSize()], padded[offset:offset+block.BlockSize()])
		}
		return out, nil
	}
	if !strings.HasSuffix(lower, "-cbc") {
		return nil, errors.New("不支持的加密模式：" + mode)
	}
	if len(iv) != block.BlockSize() {
		return nil, errors.New("AES IV 长度无效")
	}
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
	return out, nil
}

func pkcs7Pad(data []byte, size int) []byte {
	padding := size - len(data)%size
	return append(append([]byte(nil), data...), bytes.Repeat([]byte{byte(padding)}, padding)...)
}

func rsaEncrypt(data []byte, key string) ([]byte, error) {
	block, _ := pem.Decode([]byte(key))
	if block == nil {
		return nil, errors.New("RSA 公钥不是 PEM 格式")
	}
	var public *rsa.PublicKey
	if parsed, err := x509.ParsePKIXPublicKey(block.Bytes); err == nil {
		if value, ok := parsed.(*rsa.PublicKey); ok {
			public = value
		}
	}
	if public == nil {
		if parsed, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
			public = parsed
		}
	}
	if public == nil {
		return nil, errors.New("RSA 公钥无法解析")
	}
	out, err := rsa.EncryptPKCS1v15(rand.Reader, public, data)
	if err != nil {
		return nil, errors.New("RSA 加密失败")
	}
	return out, nil
}

func inflate(data []byte) ([]byte, error) {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		fallback := flate.NewReader(bytes.NewReader(data))
		defer fallback.Close()
		out, readErr := io.ReadAll(io.LimitReader(fallback, 8<<20))
		if readErr != nil {
			return nil, errors.New("解压失败")
		}
		return out, nil
	}
	defer reader.Close()
	out, err := io.ReadAll(io.LimitReader(reader, 8<<20))
	if err != nil {
		return nil, errors.New("解压失败")
	}
	return out, nil
}

func deflate(data []byte) ([]byte, error) {
	var buffer bytes.Buffer
	writer := zlib.NewWriter(&buffer)
	if _, err := writer.Write(data); err != nil {
		return nil, errors.New("压缩失败")
	}
	if err := writer.Close(); err != nil {
		return nil, errors.New("压缩失败")
	}
	return buffer.Bytes(), nil
}

// qualityWords is the page-facing label for a resolved LX address.
func QualityLabel(quality string) string {
	if strings.TrimSpace(quality) == "" {
		return "音源"
	}
	return quality
}

var _ = strconv.Itoa
