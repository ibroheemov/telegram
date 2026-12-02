package httpapi_test

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"
)

func TestVoiceMusicAndRoundVideoUploads(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	blob := bytes.Repeat([]byte{1, 2, 3, 4}, 500)

	wave := base64.StdEncoding.EncodeToString([]byte{0, 31, 7, 200})
	st, voice := e.uploadFile(a, "kind=audio&voice=1&mime=audio/ogg&duration=3&waveform="+url.QueryEscape(wave), blob)
	if st != 201 || voice["type"] != "audio" || voice["voice"] != true || voice["waveform"] != wave || num(voice["duration"]) != 3 {
		t.Fatalf("voice upload: %d %v", st, voice)
	}
	if st, _ := e.uploadFile(a, "kind=audio&voice=1&waveform=not*base64", blob); st != 400 {
		t.Fatalf("bad waveform: %d", st)
	}
	_, song := e.uploadFile(a, "kind=audio&mime=audio/mpeg&name=song.mp3&title=Blue&performer=The+Band&duration=200", blob)
	if song["title"] != "Blue" || song["performer"] != "The Band" || song["voice"] != nil {
		t.Fatalf("music upload: %v", song)
	}
	_, round := e.uploadFile(a, "kind=video&round=1&mime=video/mp4&w=384&h=384&duration=5", blob)
	if round["round"] != true {
		t.Fatalf("round video: %v", round)
	}

	// The recipient sees the attributes on the message.
	st, res := e.sendPhoto(a, "user", b.id, int64(voice["id"].(float64)), "", 10)
	if st != 200 {
		t.Fatalf("send voice: %d %v", st, res)
	}
	_, hist := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), b.token, nil)
	media := list(hist, "messages")[0].(map[string]any)["media"].(map[string]any)
	if media["voice"] != true || media["waveform"] != wave {
		t.Fatalf("recipient's voice message: %v", media)
	}
}

func previewSite(t *testing.T, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	jpg := testJPEG(t, 40, 20)
	mux := http.NewServeMux()
	mux.HandleFunc("/article", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><meta property="og:title" content="Big News"><meta property="og:description" content="Details inside">` +
			`<meta property="og:image" content="/cover.jpg"></head></html>`))
	})
	mux.HandleFunc("/cover.jpg", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpg)
	})
	mux.HandleFunc("/bare", func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("nothing"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestLinkPreviews(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	var hits atomic.Int32
	site := previewSite(t, &hits)

	st, res := e.do("GET", "/v1/link-preview?url="+url.QueryEscape(site.URL+"/article"), a.token, nil)
	if st != 200 {
		t.Fatalf("preview: %d %v", st, res)
	}
	page := res["webpage"].(map[string]any)
	if page["title"] != "Big News" || page["description"] != "Details inside" || num(page["photo_w"]) != 40 || page["photo_id"] == nil {
		t.Fatalf("preview page: %v", page)
	}
	// The second request is served from the cache.
	e.do("GET", "/v1/link-preview?url="+url.QueryEscape(site.URL+"/article"), b.token, nil)
	if hits.Load() != 1 {
		t.Fatalf("page fetched %d times, want 1", hits.Load())
	}
	// Anyone may load a preview's image, even before a message carries it.
	if st, _, _ := e.raw("GET", fmt.Sprintf("/v1/media/%d", int64(page["photo_id"].(float64))), b.token, nil); st != 200 {
		t.Fatalf("preview image for another user: %d", st)
	}

	if st, _ := e.do("GET", "/v1/link-preview?url="+url.QueryEscape(site.URL+"/bare"), a.token, nil); st != 404 {
		t.Fatalf("page without preview: %d", st)
	}
	if st, _ := e.do("GET", "/v1/link-preview?url=javascript:alert(1)", a.token, nil); st != 404 {
		t.Fatalf("bad url: %d", st)
	}

	// Sending with webpage_url attaches the preview for both sides.
	text := "look " + site.URL + "/article"
	st, res = e.do("POST", "/v1/messages", a.token, map[string]any{"peer": userPeer(b), "text": text, "random_id": 5, "webpage_url": site.URL + "/article"})
	if st != 200 || res["message"].(map[string]any)["webpage"].(map[string]any)["title"] != "Big News" {
		t.Fatalf("send with preview: %d %v", st, res)
	}
	_, hist := e.do("GET", fmt.Sprintf("/v1/messages?peer_type=user&peer_id=%d", a.id), b.token, nil)
	if list(hist, "messages")[0].(map[string]any)["webpage"] == nil {
		t.Fatalf("recipient must see the preview: %v", hist)
	}
	// A page without a preview still sends the text.
	st, res = e.do("POST", "/v1/messages", a.token, map[string]any{"peer": userPeer(b), "text": "x", "random_id": 6, "webpage_url": site.URL + "/bare"})
	if st != 200 || res["message"].(map[string]any)["webpage"] != nil {
		t.Fatalf("send without preview: %d %v", st, res)
	}
	// Forwarded copies keep the preview.
	src := msgID(e.send(a, b, "plain", 7)) - 2 // the message with the preview
	_, res = e.do("POST", "/v1/messages/forward", a.token, map[string]any{"ids": []int{src}, "random_ids": []int64{8}, "to_peer": userPeer(b)})
	if list(res, "results")[0].(map[string]any)["message"].(map[string]any)["webpage"] == nil {
		t.Fatalf("forward must keep the preview: %v", res)
	}
}
