package ypm

import (
	"errors"
	"net/url"
	"strings"
)

// splitOrigin validates one origin the way the host's managed destinations do
// and returns its canonical parts: lowercase scheme, lowercase host without
// brackets, and the port when it is not the scheme's default.
func splitOrigin(value string) (scheme, host, port string, ok bool) {
	parsed, err := url.Parse(strings.TrimSpace(value))
	if err != nil || parsed.User != nil || parsed.Hostname() == "" {
		return "", "", "", false
	}
	scheme = strings.ToLower(parsed.Scheme)
	if scheme != "https" && scheme != "http" {
		return "", "", "", false
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", "", "", false
	}
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", "", "", false
	}
	host = strings.ToLower(parsed.Hostname())
	port = parsed.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	return scheme, host, port, true
}

// hostAllowed answers whether one request may leave for this URL, under the
// plugin's declared destinations. It mirrors the host proxy's own rule so the
// plugin fails with a sentence naming its permission rather than an opaque
// proxy error. The proxy remains the authority: this check is a courtesy,
// never the boundary.
func hostAllowed(target *url.URL, hosts []string) error {
	if target == nil {
		return errors.New("插件请求的地址无效")
	}
	scheme := strings.ToLower(target.Scheme)
	if scheme != "https" && scheme != "http" {
		return errors.New("插件只能请求 http 或 https 地址")
	}
	host := strings.ToLower(target.Hostname())
	port := target.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	for _, entry := range hosts {
		if strings.HasPrefix(entry, "*.") {
			if scheme == "https" && port == "" &&
				strings.HasSuffix(host, entry[1:]) {
				return nil
			}
			continue
		}
		if strings.Contains(entry, "://") {
			entryScheme, entryHost, entryPort, ok := splitOrigin(entry)
			if ok && entryScheme == scheme && entryHost == host && entryPort == port {
				return nil
			}
			continue
		}
		if scheme == "https" && port == "" && strings.EqualFold(entry, host) {
			return nil
		}
	}
	return &MissingHostError{Host: originLabel(scheme, host, port)}
}

// MissingHostError names a destination the plugin declared nowhere. The page
// turns it into an instruction: install a plugin that declares this host, or
// fill in the setting it asks for.
type MissingHostError struct {
	Host string
}

func (e *MissingHostError) Error() string {
	return "插件要访问 " + e.Host + "，但它没有声明这个网络目的地"
}

func originLabel(scheme, host, port string) string {
	if port == "" {
		return scheme + "://" + host
	}
	return scheme + "://" + host + ":" + port
}
