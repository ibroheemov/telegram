package linkpreview

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	p := parse(`<html><head>
		<title>Fallback title</title>
		<meta property="og:title" content="The &amp; Title">
		<meta name='description' content='  plain
		   description '>
		<meta property="og:image" content="/img.png">
		<meta property="og:site_name" content="Example">
		</head><body><meta property="og:title" content="ignored after head"></body></html>`)
	if p.Title != "The & Title" || p.Description != "plain description" || p.ImageURL != "/img.png" || p.SiteName != "Example" {
		t.Fatalf("parsed: %+v", p)
	}
	if q := parse(`<head><title> Only title </title></head>`); q.Title != "Only title" || q.Empty() {
		t.Fatalf("title fallback: %+v", q)
	}
}

func TestPublic(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "10.1.2.3", "192.168.0.1", "172.16.5.5", "169.254.169.254", "100.64.1.1",
		"0.0.0.0", "::1", "fe80::1", "fc00::1", "::ffff:127.0.0.1", "224.0.0.1", "64:ff9b::a00:1"} {
		if Public(netip.MustParseAddr(s)) {
			t.Errorf("%s must not be public", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "2606:4700::1111"} {
		if !Public(netip.MustParseAddr(s)) {
			t.Errorf("%s must be public", s)
		}
	}
}

func TestFetchBlocksInternalAddresses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<head><title>secret</title></head>`))
	}))
	defer srv.Close()
	// The test server listens on 127.0.0.1 with a non-default port: both are refused.
	if _, err := New(2*time.Second).Fetch(context.Background(), srv.URL); err == nil {
		t.Fatal("fetch of a loopback address must fail")
	}
	f := New(2 * time.Second)
	f.client.Transport.(*http.Transport).DialContext = nil // keep the dial check, allow any port
	if err := f.checkDial("tcp", "127.0.0.1:80", nil); !errors.Is(err, ErrBlocked) {
		t.Fatalf("dial check: %v", err)
	}
}

func TestFetchResolvesImageAndFollowsRedirect(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/page", http.StatusFound) })
	mux.HandleFunc("/page", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<head><meta property="og:title" content="Hi"><meta property="og:image" content="pic.png"></head>`))
	})
	mux.HandleFunc("/file", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte("%PDF"))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	f := NewForTests(2 * time.Second)
	p, err := f.Fetch(context.Background(), srv.URL+"/start")
	if err != nil || p.Title != "Hi" || p.URL != srv.URL+"/page" || p.ImageURL != srv.URL+"/pic.png" || p.SiteName != "127.0.0.1" {
		t.Fatalf("fetch: %+v %v", p, err)
	}
	if _, err := f.Fetch(context.Background(), srv.URL+"/file"); !errors.Is(err, ErrNoPage) {
		t.Fatalf("non-html: %v", err)
	}
}

func TestNormalize(t *testing.T) {
	if u, err := Normalize("Example.com/a#frag"); err != nil || u != "https://example.com/a" {
		t.Fatalf("normalize: %q %v", u, err)
	}
	for _, bad := range []string{"ftp://x.com", "javascript:alert(1)", "https://user:pw@x.com", "https://"} {
		if _, err := Normalize(bad); err == nil {
			t.Errorf("%q must be rejected", bad)
		}
	}
}
