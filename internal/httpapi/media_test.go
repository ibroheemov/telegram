package httpapi_test

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"testing"
	"time"
)

func testJPEG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 90, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func (e *env) raw(method, path, token string, body []byte) (int, []byte, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, bytes.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b, resp.Header
}

func (e *env) upload(u user, data []byte) int64 {
	e.t.Helper()
	st, b, _ := e.raw("POST", "/v1/media/photos", u.token, data)
	if st != http.StatusCreated {
		e.t.Fatalf("upload: %d %s", st, b)
	}
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return int64(out["id"].(float64))
}

func (e *env) sendPhoto(from user, peerType string, peerID, mediaID int64, caption string, randomID int64) (int, map[string]any) {
	return e.do("POST", "/v1/messages", from.token, map[string]any{
		"peer": map[string]any{"type": peerType, "id": peerID}, "text": caption, "random_id": randomID,
		"media": map[string]any{"photo_id": mediaID},
	})
}

func TestPhotoUploadValidation(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")

	if st, _, _ := e.raw("POST", "/v1/media/photos", "", testJPEG(t, 4, 4)); st != 401 {
		t.Fatalf("anonymous upload: %d", st)
	}
	if st, b, _ := e.raw("POST", "/v1/media/photos", a.token, []byte("not an image")); st != 415 {
		t.Fatalf("garbage upload: %d %s", st, b)
	}
	if st, _, _ := e.raw("POST", "/v1/media/photos", a.token, nil); st != 415 {
		t.Fatalf("empty upload: %d", st)
	}
	if st, _, _ := e.raw("POST", "/v1/media/photos", a.token, make([]byte, 21<<20)); st != 413 {
		t.Fatalf("oversized upload: %d", st)
	}
	id := e.upload(a, testJPEG(t, 32, 16))
	st, b, h := e.raw("GET", "/v1/media/"+itoa(id), a.token, nil)
	if st != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("owner fetch: %d %v", st, h)
	}
	if !bytes.Equal(b, testJPEG(t, 32, 16)) {
		t.Fatal("stored bytes differ from upload")
	}
}

func TestSendPhotoToUser(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")

	id := e.upload(a, testJPEG(t, 64, 48))

	// A different user cannot use or read someone else's upload.
	if st, r := e.sendPhoto(c, "user", b.id, id, "", 1); st != 404 || errCode(r) != "media_not_found" {
		t.Fatalf("using foreign media: %d %v", st, r)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), b.token, nil); st != 404 {
		t.Fatalf("recipient reads before send: %d", st)
	}

	st, res := e.sendPhoto(a, "user", b.id, id, "look", 2)
	if st != 200 {
		t.Fatalf("send photo: %d %v", st, res)
	}
	m := res["message"].(map[string]any)["media"].(map[string]any)
	if m["type"] != "photo" || int64(m["id"].(float64)) != id || m["width"].(float64) != 64 || m["height"].(float64) != 48 {
		t.Fatalf("media in send response: %v", m)
	}

	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), b.token, nil); st != 200 {
		t.Fatalf("recipient fetch: %d", st)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), c.token, nil); st != 404 {
		t.Fatalf("outsider fetch: %d", st)
	}

	_, hist := e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	msgs := list(hist, "messages")
	if len(msgs) != 1 || msgs[0].(map[string]any)["media"] == nil || msgs[0].(map[string]any)["text"] != "look" {
		t.Fatalf("history: %v", hist)
	}
	_, dl := e.do("GET", "/v1/dialogs", b.token, nil)
	if top := list(dl, "dialogs")[0].(map[string]any)["top_message"].(map[string]any); top["media"] == nil {
		t.Fatalf("dialog top message lost media: %v", top)
	}
	_, diff := e.do("GET", "/v1/updates/difference?pts=0", b.token, nil)
	if !bytes.Contains(mustJSON(diff), []byte(`"photo"`)) {
		t.Fatalf("difference lacks media: %v", diff)
	}

	// Retrying the same random_id must not create a second message.
	if st, _ := e.sendPhoto(a, "user", b.id, id, "look", 2); st != 200 {
		t.Fatalf("retry: %d", st)
	}
	_, hist = e.do("GET", "/v1/messages?peer_type=user&peer_id="+itoa(a.id), b.token, nil)
	if len(list(hist, "messages")) != 1 {
		t.Fatalf("duplicate on retry: %v", hist)
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestPhotoCaptionRules(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	id := e.upload(a, testJPEG(t, 8, 8))

	if st, r := e.send2(a, b, "", 1); st != 400 || errCode(r) != "invalid_text" {
		t.Fatalf("empty text without media: %d %v", st, r)
	}
	long := string(bytes.Repeat([]byte("x"), 1025))
	if st, r := e.sendPhoto(a, "user", b.id, id, long, 2); st != 400 || errCode(r) != "invalid_text" {
		t.Fatalf("caption over 1024: %d %v", st, r)
	}
	if st, r := e.sendPhoto(a, "user", b.id, 0, "x", 3); st != 400 {
		t.Fatalf("zero media id: %d %v", st, r)
	}
	st, res := e.sendPhoto(a, "user", b.id, id, "", 4)
	if st != 200 {
		t.Fatalf("photo with empty caption: %d %v", st, res)
	}
	mid := int(res["message"].(map[string]any)["id"].(float64))

	// The caption can be added, changed and cleared; clearing text on a text-only message is rejected.
	for _, txt := range []string{"caption", ""} {
		if st, r := e.do("PATCH", "/v1/messages/"+itoa(int64(mid)), a.token, map[string]any{"text": txt}); st != 200 {
			t.Fatalf("edit caption %q: %d %v", txt, st, r)
		}
	}
	tm := e.send(a, b, "plain", 5)["message"].(map[string]any)["id"].(float64)
	if st, r := e.do("PATCH", "/v1/messages/"+itoa(int64(tm)), a.token, map[string]any{"text": ""}); st != 400 {
		t.Fatalf("clearing text message: %d %v", st, r)
	}
}

func (e *env) send2(from, to user, text string, randomID int64) (int, map[string]any) {
	return e.do("POST", "/v1/messages", from.token, map[string]any{
		"peer": map[string]any{"type": "user", "id": to.id}, "text": text, "random_id": randomID,
	})
}

func TestSendPhotoToGroupAndRevoke(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	d := e.newUser("d@example.com", "dave_d")
	chatID, _ := e.createGroup(a, "team", b, c)

	id := e.upload(a, testJPEG(t, 20, 20))
	if st, r := e.sendPhoto(a, "chat", chatID, id, "group pic", 1); st != 200 {
		t.Fatalf("group photo: %d %v", st, r)
	}
	for _, m := range []user{a, b, c} {
		if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), m.token, nil); st != 200 {
			t.Fatalf("member %d fetch: %d", m.id, st)
		}
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), d.token, nil); st != 404 {
		t.Fatalf("non-member fetch: %d", st)
	}

	_, hist := e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), b.token, nil)
	mid := int64(list(hist, "messages")[0].(map[string]any)["id"].(float64))
	if st, r := e.do("POST", "/v1/messages/delete", b.token, map[string]any{"ids": []int64{mid}, "revoke": false}); st != 200 {
		t.Fatalf("delete for me: %d %v", st, r)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), b.token, nil); st != 404 {
		t.Fatalf("fetch after deleting own copy: %d", st)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), c.token, nil); st != 200 {
		t.Fatalf("other member lost access: %d", st)
	}

	_, hist = e.do("GET", "/v1/messages?peer_type=chat&peer_id="+itoa(chatID), a.token, nil)
	amid := int64(list(hist, "messages")[0].(map[string]any)["id"].(float64))
	if st, r := e.do("POST", "/v1/messages/delete", a.token, map[string]any{"ids": []int64{amid}, "revoke": true}); st != 200 {
		t.Fatalf("revoke: %d %v", st, r)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), c.token, nil); st != 404 {
		t.Fatalf("fetch after revoke: %d", st)
	}
}

func TestPhotoWebSocketDelivery(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	ws := e.dialWS(b.token)
	defer ws.CloseNow()
	id := e.upload(a, testJPEG(t, 10, 10))
	e.sendPhoto(a, "user", b.id, id, "", 1)
	for i := 0; i < 5; i++ {
		ev, ok := readWS(t, ws, 3*time.Second)
		if !ok {
			break
		}
		if bytes.Contains(mustJSON(ev), []byte(`"photo"`)) {
			return
		}
	}
	t.Fatal("no websocket event carried the photo")
}

func TestUserAvatar(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	id := e.upload(a, testJPEG(t, 40, 40))

	if st, r := e.do("PUT", "/v1/me/avatar", b.token, map[string]any{"photo_id": id}); st != 404 || errCode(r) != "media_not_found" {
		t.Fatalf("using someone else's upload: %d %v", st, r)
	}
	if st, _ := e.do("PUT", "/v1/me/avatar", a.token, map[string]any{"photo_id": 0}); st != 400 {
		t.Fatalf("zero id: %d", st)
	}
	st, me := e.do("PUT", "/v1/me/avatar", a.token, map[string]any{"photo_id": id})
	if st != 200 || int64(me["avatar_id"].(float64)) != id {
		t.Fatalf("set avatar: %d %v", st, me)
	}

	// Anyone signed in can see the avatar, and it shows up on the user object.
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), b.token, nil); st != 200 {
		t.Fatalf("other user fetching avatar: %d", st)
	}
	_, us := e.do("GET", "/v1/users?ids="+itoa(a.id), b.token, nil)
	if got := list(us, "users")[0].(map[string]any)["avatar_id"]; got == nil || int64(got.(float64)) != id {
		t.Fatalf("user avatar_id: %v", us)
	}

	st, me = e.do("DELETE", "/v1/me/avatar", a.token, nil)
	if st != 200 || me["avatar_id"] != nil {
		t.Fatalf("remove avatar: %d %v", st, me)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), b.token, nil); st != 404 {
		t.Fatalf("removed avatar still readable by strangers: %d", st)
	}
}

func TestGroupAvatar(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")
	chatID, _ := e.createGroup(a, "team", b)
	id := e.upload(b, testJPEG(t, 30, 30))

	if st, _ := e.do("PUT", "/v1/groups/"+itoa(chatID)+"/avatar", c.token, map[string]any{"photo_id": id}); st == 200 {
		t.Fatal("a non-member changed the group photo")
	}
	st, res := e.do("PUT", "/v1/groups/"+itoa(chatID)+"/avatar", b.token, map[string]any{"photo_id": id})
	if st != 200 {
		t.Fatalf("set group avatar: %d %v", st, res)
	}
	svc := res["message"].(map[string]any)["service"].(map[string]any)
	if svc["type"] != "chat_edit_photo" || int64(svc["photo_id"].(float64)) != id {
		t.Fatalf("service message: %v", svc)
	}
	d := e.dialogFor(a, chatID)
	chats := list(func() map[string]any { _, r := e.do("GET", "/v1/dialogs", a.token, nil); return r }(), "chats")
	found := false
	for _, raw := range chats {
		ch := raw.(map[string]any)
		if int64(ch["id"].(float64)) == chatID && ch["avatar_id"] != nil && int64(ch["avatar_id"].(float64)) == id {
			found = true
		}
	}
	if d == nil || !found {
		t.Fatalf("group avatar_id missing from the other member's chats: %v", chats)
	}
	if st, _, _ := e.raw("GET", "/v1/media/"+itoa(id), a.token, nil); st != 200 {
		t.Fatalf("member fetch: %d", st)
	}

	if st, _ := e.do("DELETE", "/v1/groups/"+itoa(chatID)+"/avatar", a.token, nil); st != 200 {
		t.Fatalf("remove group avatar: %d", st)
	}
}

func (e *env) uploadFile(u user, query string, data []byte) (int, map[string]any) {
	e.t.Helper()
	st, b, _ := e.raw("POST", "/v1/media/files?"+query, u.token, data)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return st, out
}

func TestFileAndVideoUpload(t *testing.T) {
	e := setup(t, 15*time.Minute)
	a := e.newUser("a@example.com", "alice_a")
	b := e.newUser("b@example.com", "bobby_b")
	c := e.newUser("c@example.com", "carol_c")

	blob := bytes.Repeat([]byte("0123456789"), 1000)
	if st, _ := e.uploadFile(a, "kind=image&name=x", blob); st != 400 {
		t.Fatalf("bad kind: %d", st)
	}
	if st, _ := e.uploadFile(a, "kind=document", nil); st != 400 {
		t.Fatalf("empty file: %d", st)
	}
	if st, _ := e.uploadFile(a, "kind=document", make([]byte, 6<<20)); st != 413 {
		t.Fatalf("over the limit: %d", st)
	}
	thumb := e.upload(a, testJPEG(t, 16, 9))
	if st, _ := e.uploadFile(b, "kind=video&thumb_id="+itoa(thumb), blob); st != 404 {
		t.Fatalf("someone else's thumbnail: %d", st)
	}

	st, up := e.uploadFile(a, "kind=video&mime=video/mp4&name=clip.mp4&duration=12&w=320&h=180&thumb_id="+itoa(thumb), blob)
	if st != 201 {
		t.Fatalf("video upload: %d %v", st, up)
	}
	vid := int64(up["id"].(float64))
	st, res := e.sendPhoto(a, "user", b.id, vid, "clip", 1)
	if st != 200 {
		t.Fatalf("send video: %d %v", st, res)
	}
	m := res["message"].(map[string]any)["media"].(map[string]any)
	if m["type"] != "video" || m["name"] != "clip.mp4" || m["mime"] != "video/mp4" || m["duration"].(float64) != 12 ||
		int64(m["thumb_id"].(float64)) != thumb || m["width"].(float64) != 320 {
		t.Fatalf("video media: %v", m)
	}

	// The recipient can read the whole file, a byte range and the preview; outsiders cannot.
	code, full, h := e.raw("GET", "/v1/media/"+itoa(vid), b.token, nil)
	if code != 200 || !bytes.Equal(full, blob) || h.Get("Content-Type") != "video/mp4" || h.Get("Content-Disposition") != "attachment" {
		t.Fatalf("recipient download: %d %v", code, h)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/v1/media/"+itoa(vid), nil)
	req.Header.Set("Authorization", "Bearer "+b.token)
	req.Header.Set("Range", "bytes=100-199")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	part, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || !bytes.Equal(part, blob[100:200]) {
		t.Fatalf("range: %d len=%d", resp.StatusCode, len(part))
	}
	if code, _, h := e.raw("GET", "/v1/media/"+itoa(vid)+"/thumb", b.token, nil); code != 200 || h.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("thumb: %d %v", code, h)
	}
	if code, _, _ := e.raw("GET", "/v1/media/"+itoa(vid), c.token, nil); code != 404 {
		t.Fatalf("outsider download: %d", code)
	}
	if code, _, _ := e.raw("GET", "/v1/media/"+itoa(vid)+"/thumb", c.token, nil); code != 404 {
		t.Fatalf("outsider thumb: %d", code)
	}

	// A plain document has no thumbnail and a sanitized name.
	st, up = e.uploadFile(a, "kind=document&name=..%2Freport.pdf&mime=text/html", blob)
	if st != 201 {
		t.Fatalf("document upload: %d %v", st, up)
	}
	doc := int64(up["id"].(float64))
	_, res = e.sendPhoto(a, "user", b.id, doc, "", 2)
	m = res["message"].(map[string]any)["media"].(map[string]any)
	if m["type"] != "document" || m["name"] != "..report.pdf" || m["thumb_id"] != nil {
		t.Fatalf("document media: %v", m)
	}
	if code, _, _ := e.raw("GET", "/v1/media/"+itoa(doc)+"/thumb", b.token, nil); code != 404 {
		t.Fatalf("thumb of a file without one: %d", code)
	}
}

func bytesContains(b []byte, s string) bool { return bytes.Contains(b, []byte(s)) }
