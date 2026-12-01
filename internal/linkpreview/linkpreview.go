// Package linkpreview fetches the title, description and image a web page offers for link previews.
//
// The server fetches URLs that users type, so every connection is checked: only http and https on their default
// ports, and never to loopback, private, link-local or other internal addresses, including after redirects.
package linkpreview

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	maxPageBytes  = 1 << 20
	maxImageBytes = 5 << 20
	maxRedirects  = 3
	maxTextRunes  = 300
	userAgent     = "JamgramBot/1.0 (link preview)"
)

var (
	ErrBlocked  = errors.New("address not allowed")
	ErrNoPage   = errors.New("not an html page")
	ErrBadURL   = errors.New("unsupported url")
	ErrTooLarge = errors.New("response too large")
)

// Page is what a preview shows.
type Page struct {
	URL         string `json:"url"`
	SiteName    string `json:"site_name,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	ImageURL    string `json:"-"`
}

// Empty reports whether the page offers nothing worth showing.
func (p Page) Empty() bool { return p.Title == "" && p.Description == "" && p.ImageURL == "" }

type Fetcher struct {
	client *http.Client
	// allowInternal turns off the address checks; only tests that serve pages from localhost set it.
	allowInternal bool
}

// New returns a fetcher that refuses internal addresses.
func New(timeout time.Duration) *Fetcher {
	return newFetcher(timeout, false)
}

// NewForTests returns a fetcher that may reach localhost.
func NewForTests(timeout time.Duration) *Fetcher {
	return newFetcher(timeout, true)
}

func newFetcher(timeout time.Duration, allowInternal bool) *Fetcher {
	f := &Fetcher{allowInternal: allowInternal}
	dialer := &net.Dialer{Timeout: timeout, Control: f.checkDial}
	transport := &http.Transport{
		Proxy:                 nil, // a proxy would hide the real destination from checkDial
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   timeout,
		ResponseHeaderTimeout: timeout,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
	}
	f.client = &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			return f.checkURL(req.URL)
		},
	}
	return f
}

// Normalize checks that raw is a URL the fetcher may load and returns its canonical form.
// A missing scheme means https.
func Normalize(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || len(raw) > 2048 {
		return "", ErrBadURL
	}
	u.Fragment = ""
	u.Host = strings.ToLower(u.Host)
	return u.String(), nil
}

func (f *Fetcher) checkURL(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" || u.User != nil {
		return ErrBadURL
	}
	if f.allowInternal {
		return nil
	}
	if p := u.Port(); p != "" && !(u.Scheme == "http" && p == "80") && !(u.Scheme == "https" && p == "443") {
		return ErrBlocked
	}
	return nil
}

// checkDial runs after DNS resolution with the address actually being dialled, so names that resolve to internal
// addresses (or change between lookups) are caught too.
func (f *Fetcher) checkDial(network, address string, _ syscall.RawConn) error {
	if f.allowInternal {
		return nil
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrBlocked
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !Public(ip) {
		return ErrBlocked
	}
	return nil
}

var internalPrefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),  // IETF protocol assignments
	netip.MustParsePrefix("198.18.0.0/15"), // benchmarking
	netip.MustParsePrefix("64:ff9b::/96"),  // NAT64, may reach internal IPv4
	netip.MustParsePrefix("2002::/16"),     // 6to4, may embed internal IPv4
}

// Public reports whether ip is an ordinary internet address.
func Public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() || !ip.IsGlobalUnicast() {
		return false
	}
	for _, p := range internalPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (f *Fetcher) get(ctx context.Context, rawURL, accept string, limit int64) (*http.Response, []byte, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, ErrBadURL
	}
	if err := f.checkURL(u); err != nil {
		return nil, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, nil, ErrBadURL
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > limit {
		return nil, nil, ErrTooLarge
	}
	return resp, body, nil
}

// Fetch loads an html page and reads its preview tags. The returned Page's URL is the final URL after redirects.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) (Page, error) {
	resp, body, err := f.get(ctx, rawURL, "text/html,application/xhtml+xml", maxPageBytes)
	if err != nil {
		return Page{}, err
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if mt != "text/html" && mt != "application/xhtml+xml" {
		return Page{}, ErrNoPage
	}
	p := parse(string(body))
	p.URL = resp.Request.URL.String()
	if p.ImageURL != "" {
		if ref, err := url.Parse(p.ImageURL); err == nil {
			p.ImageURL = resp.Request.URL.ResolveReference(ref).String()
		} else {
			p.ImageURL = ""
		}
	}
	if p.SiteName == "" {
		p.SiteName = strings.TrimPrefix(resp.Request.URL.Hostname(), "www.")
	}
	return p, nil
}

// Image loads a preview image of at most 5 MB.
func (f *Fetcher) Image(ctx context.Context, rawURL string) ([]byte, error) {
	_, body, err := f.get(ctx, rawURL, "image/jpeg,image/png", maxImageBytes)
	return body, err
}

var (
	metaRe  = regexp.MustCompile(`(?is)<meta\s[^>]*>`)
	attrRe  = regexp.MustCompile(`(?is)([a-z:_-]+)\s*=\s*("([^"]*)"|'([^']*)')`)
	titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	spaceRe = regexp.MustCompile(`\s+`)
)

func parse(doc string) Page {
	if i := strings.Index(strings.ToLower(doc), "</head>"); i >= 0 {
		doc = doc[:i]
	}
	tags := map[string]string{}
	for _, m := range metaRe.FindAllString(doc, -1) {
		attrs := map[string]string{}
		for _, a := range attrRe.FindAllStringSubmatch(m, -1) {
			attrs[strings.ToLower(a[1])] = a[3] + a[4]
		}
		key := strings.ToLower(attrs["property"])
		if key == "" {
			key = strings.ToLower(attrs["name"])
		}
		if key != "" && attrs["content"] != "" {
			if _, seen := tags[key]; !seen {
				tags[key] = attrs["content"]
			}
		}
	}
	first := func(keys ...string) string {
		for _, k := range keys {
			if v := clean(tags[k]); v != "" {
				return v
			}
		}
		return ""
	}
	p := Page{
		SiteName:    first("og:site_name"),
		Title:       first("og:title", "twitter:title"),
		Description: first("og:description", "twitter:description", "description"),
		ImageURL:    strings.TrimSpace(html.UnescapeString(first("og:image:secure_url", "og:image", "twitter:image"))),
	}
	if p.Title == "" {
		if m := titleRe.FindStringSubmatch(doc); m != nil {
			p.Title = clean(m[1])
		}
	}
	return p
}

func clean(s string) string {
	s = strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(s), " "))
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	if utf8.RuneCountInString(s) > maxTextRunes {
		s = string([]rune(s)[:maxTextRunes-1]) + "…"
	}
	return s
}
