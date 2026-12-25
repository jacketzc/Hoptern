package update

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"
)

func newTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport
	}
	t := base.Clone()
	t.Proxy = func(r *http.Request) (*url.URL, error) {
		if os.Getenv("HTTPS_PROXY") != "" || os.Getenv("https_proxy") != "" {
			return http.ProxyFromEnvironment(r)
		}
		proxy, bypass := systemProxy(r.Context())
		if proxy == "" {
			return nil, nil
		}
		for _, pattern := range strings.FieldsFunc(strings.ToLower(bypass+","+os.Getenv("NO_PROXY")+","+os.Getenv("no_proxy")), func(r rune) bool { return r == ',' || r == ';' }) {
			pattern = strings.TrimSpace(pattern)
			host := r.URL.Hostname()
			matched, _ := path.Match(pattern, host)
			if matched || strings.HasSuffix(host, "."+strings.TrimPrefix(pattern, ".")) {
				return nil, nil
			}
		}
		if !strings.Contains(proxy, "://") {
			proxy = "http://" + proxy
		}
		return url.Parse(proxy)
	}
	return t
}

func redirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 || via[0].URL.String() == latest || req.URL.Scheme != "https" || req.URL.User != nil || req.URL.Fragment != "" {
		return ErrSource
	}
	switch req.URL.Host {
	case "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com":
	default:
		return ErrSource
	}
	// Signed distribution URLs must never be forwarded as referrers.
	req.Header.Del("Referer")
	return nil
}

func requestError(ctx context.Context, err error) error {
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		return context.Canceled
	case errors.Is(err, ErrSource):
		return ErrSource
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded):
		return ErrTimeout
	default:
		return ErrNetwork // net/url errors may contain temporary credentials.
	}
}

func (c *Client) limit(h http.Header) {
	now := c.now()
	until := now.Add(time.Minute)
	retry := h.Get("Retry-After")
	if sec, err := strconv.ParseUint(retry, 10, 32); err == nil {
		until = now.Add(time.Duration(sec) * time.Second)
	} else if t, err := http.ParseTime(retry); err == nil {
		until = t
	}
	if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil && time.Unix(n, 0).After(until) {
		until = time.Unix(n, 0)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if until.After(c.prefs.Retry) {
		c.prefs.Retry = until
		_ = c.save(c.prefs)
	}
}

func (c *Client) get(ctx context.Context, target string) (*http.Response, error) {
	// Check here as well as in Check: a download can issue separate
	// requests for the checksum manifest and the selected release asset.
	c.mu.Lock()
	blocked := c.now().Before(c.prefs.Retry)
	c.mu.Unlock()
	if blocked {
		return nil, ErrLimited
	}
	api := target == latest
	client := http.Client{Transport: c.transport, CheckRedirect: redirect}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, ErrSource
	}
	req.Header.Set("User-Agent", "Hoptern")
	if api {
		req.Header.Set("Accept", "application/vnd.github+json")
	} else {
		req.Header.Set("Accept", "application/octet-stream")
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, requestError(ctx, err)
	}
	limited := resp.StatusCode == 429 || resp.StatusCode == 403 && (resp.Header.Get("Retry-After") != "" || resp.Header.Get("X-RateLimit-Remaining") == "0")
	if limited || api && resp.Header.Get("X-RateLimit-Remaining") == "0" {
		c.limit(resp.Header)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		if limited {
			return nil, ErrLimited
		}
		return nil, ErrNetwork
	}
	return resp, nil
}

func (c *Client) read(ctx context.Context, target string, limit int64) ([]byte, error) {
	resp, err := c.get(ctx, target)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, requestError(ctx, err)
	}
	if int64(len(b)) > limit {
		return nil, ErrLength
	}
	return b, nil
}
