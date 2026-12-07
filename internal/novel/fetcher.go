package novel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// userAgent is an honest identifier: zlib does not disguise itself, and a
	// site that blocks it is politely left alone.
	userAgent = "zlib-novel (+https://github.com/heartleo/zlib)"
	// maxBodyBytes caps one response.
	maxBodyBytes = 4 << 20
	maxRedirects = 5
)

// ErrBlocked means the site answered 403 or 429: zlib stops instead of
// working around access controls.
var ErrBlocked = errors.New("the site refused the request; zlib does not bypass access controls")

// errBlocked is the package-internal spelling of ErrBlocked.
var errBlocked = ErrBlocked

// Fetcher is the only HTTP client of the package. It paces requests per host
// and follows redirects within one host and scheme only.
type Fetcher struct {
	client *http.Client
	sleep  sleepFunc

	mu     sync.Mutex
	pacers map[string]*pacer
}

// NewFetcher returns the transport the CLI hands to NewEngine: one client,
// paced per host, following redirects within one host and scheme only.
func NewFetcher() *Fetcher {
	return newFetcher(nil)
}

func newFetcher(sleep sleepFunc) *Fetcher {
	return &Fetcher{
		client: &http.Client{
			Transport: http.DefaultTransport,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				if req.URL.Host != via[0].URL.Host || req.URL.Scheme != via[0].URL.Scheme {
					return fmt.Errorf("refusing to follow the redirect from %s to %s", via[0].URL.Host, req.URL.Host)
				}
				return nil
			},
		},
		sleep:  sleep,
		pacers: map[string]*pacer{},
	}
}

// fetch gets a page. method may be GET or POST with a form-encoded body.
// It returns the raw bytes, the Content-Type header and the final URL after
// redirects.
func (f *Fetcher) fetch(ctx context.Context, method, pageURL, body string, delay time.Duration) ([]byte, string, string, error) {
	u, err := url.Parse(pageURL)
	if err != nil {
		return nil, "", "", fmt.Errorf("bad URL %q: %w", pageURL, err)
	}
	p := f.pacerFor(u.Host, delay)
	if err := p.wait(ctx); err != nil {
		return nil, "", "", err
	}
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, pageURL, reader)
	if err != nil {
		return nil, "", "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.8")
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, "", "", fmt.Errorf("%w (%s answered %d)", errBlocked, u.Host, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("unexpected status %d from %s", resp.StatusCode, u.Host)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) > maxBodyBytes {
		return nil, "", "", fmt.Errorf("the response from %s is larger than %d MiB", u.Host, maxBodyBytes>>20)
	}
	final := resp.Request.URL.String()
	return data, resp.Header.Get("Content-Type"), final, nil
}

func (f *Fetcher) pacerFor(host string, delay time.Duration) *pacer {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.pacers[host]
	if p == nil {
		p = newPacer(delay, f.sleep)
		f.pacers[host] = p
	}
	return p
}
