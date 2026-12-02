package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/ibroheemov/jamgram-server/internal/auth"
	"github.com/ibroheemov/jamgram-server/internal/store"
)

// TURNConfig tells clients where the relay for call media is. Credentials are derived per user from the shared
// secret (coturn "use-auth-secret"), so nothing long-lived reaches the app.
type TURNConfig struct {
	Host   string
	Port   int
	Secret string
}

type Option func(*Server)

// WithTURN enables call media relaying through the given TURN server.
func WithTURN(t TURNConfig) Option { return func(s *Server) { s.turn = t } }

// dhPrimeHex is the 2048-bit safe prime Telegram clients recognise without a primality test; the generator is 3.
const dhPrimeHex = "c71caeb9c6b1c9048e6c522f70f13f73980d40238e3e21c14934d037563d930f48198a0aa7c14058229493d22530f4dbfa336f6e0ac925139543aed44cce7c3720fd51f69458705ac68cd4fe6b6b13abdc9746512969328454f18faf8c595f642477fe96bb2a941d5bcd1d4ac8cc49880708fa9b378e3c4f3a9060bee67cf9a4a4a695811051907e162753b56b0f6b410dba74d8a84b2a14b3144e0ef1284754fd17ed950d5965b4b9dd46582db1178d169c6bc465b0d6ff9ca3928fef5b9ae4e418fc15e83ebea0f87fa9ff5eed70050ded2849f47bf959d956850ce929851f0d8115f635b105ee2e4e15d04b2454bf6f4fadf034b10403119cd8e3b92fcc5b"

const (
	dhVersion   = 1
	dhGenerator = 3
)

type callConnection struct {
	Type     string `json:"type"`
	ID       int64  `json:"id"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	TURN     bool   `json:"turn"`
	STUN     bool   `json:"stun"`
}

type callJSON struct {
	store.Call
	Connections []callConnection `json:"connections,omitempty"`
}

func (s *Server) callView(c store.Call, viewer int64) callJSON {
	v := callJSON{Call: c.ForViewer(viewer)}
	if c.State == "confirmed" {
		v.Connections = s.connectionsFor(viewer)
	}
	return v
}

func (s *Server) connectionsFor(userID int64) []callConnection {
	if s.turn.Host == "" {
		return nil
	}
	expiry := time.Now().Add(6 * time.Hour).Unix()
	username := strconv.FormatInt(expiry, 10) + ":" + strconv.FormatInt(userID, 10)
	mac := hmac.New(sha1.New, []byte(s.turn.Secret))
	mac.Write([]byte(username))
	return []callConnection{{
		Type: "webrtc", ID: 1, Host: s.turn.Host, Port: s.turn.Port, Username: username,
		Password: base64.StdEncoding.EncodeToString(mac.Sum(nil)), TURN: true, STUN: true,
	}}
}

// handleCallConfig gives the key-exchange parameters. random must differ per request, so it is fresh each time.
func (s *Server) handleCallConfig(w http.ResponseWriter, _ *http.Request, _ auth.Principal) {
	p, _ := new(big.Int).SetString(dhPrimeHex, 16)
	random := make([]byte, 256)
	if _, err := rand.Read(random); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", "internal error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"g": dhGenerator, "p": p.Bytes(), "version": dhVersion, "random": random,
		"ring_timeout_ms": int(store.RingTimeout / time.Millisecond)})
}

func (s *Server) callEventPayload(ctx context.Context, c store.Call, to int64) []byte {
	users := s.usersFor(ctx, map[int64]struct{}{c.Other(to): {}})
	payload, _ := json.Marshal(map[string]any{"type": "call", "call": s.callView(c, to), "users": users})
	return payload
}

func (s *Server) sendCallEvent(ctx context.Context, c store.Call, to int64) {
	s.hub.Publish(to, s.callEventPayload(ctx, c, to), "")
}

func (s *Server) finishCall(w http.ResponseWriter, r *http.Request, p auth.Principal, c store.Call, ds []store.Delivery, notify bool) {
	if len(ds) > 0 {
		s.publish(r.Context(), ds, 0, "")
	}
	other := c.Other(p.UserID)
	if notify {
		s.sendCallEvent(r.Context(), c, other)
	}
	writeJSON(w, http.StatusOK, map[string]any{"call": s.callView(c, p.UserID)})
}

func validProtocol(raw json.RawMessage) json.RawMessage {
	var probe map[string]any
	if len(raw) == 0 || len(raw) > 2048 || json.Unmarshal(raw, &probe) != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func (s *Server) handleCreateCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var req struct {
		UserID   int64           `json:"user_id"`
		GAHash   []byte          `json:"g_a_hash"`
		Protocol json.RawMessage `json:"protocol"`
		Video    bool            `json:"video"`
	}
	if !decode(w, r, &req) {
		return
	}
	if req.UserID <= 0 || len(req.GAHash) == 0 || len(req.GAHash) > 64 {
		writeError(w, http.StatusBadRequest, "invalid_call", "user_id and g_a_hash are required")
		return
	}
	c, ds, err := s.store.CreateCall(r.Context(), p.UserID, req.UserID, req.GAHash, validProtocol(req.Protocol), req.Video)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if c.Live() {
		s.sendCallEvent(r.Context(), c, req.UserID)
		s.pushIncomingCall(c)
	}
	s.finishCall(w, r, p, c, ds, false)
}

// pushIncomingCall wakes a callee who has no live connection so the device can fetch the call and ring.
func (s *Server) pushIncomingCall(c store.Call) {
	if s.hub.IsConnected(c.CalleeID) {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		byUser, err := s.store.DeviceTokens(ctx, []int64{c.CalleeID})
		if err != nil {
			s.log.Error("load device tokens", "err", err)
			return
		}
		tokens := byUser[c.CalleeID]
		if len(tokens) == 0 {
			return
		}
		invalid, err := s.pusher.Send(ctx, tokens, map[string]string{"type": "call", "call_id": strconv.FormatInt(c.ID, 10), "from": strconv.FormatInt(c.CallerID, 10)})
		if err != nil {
			s.log.Error("call push failed", "err", err)
		}
		if len(invalid) > 0 {
			_ = s.store.RemoveDevices(ctx, invalid)
		}
	}()
}

func callID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid_id", "id must be a positive integer")
		return 0, false
	}
	return id, true
}

func (s *Server) handleGetCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	c, ds, err := s.store.GetCall(r.Context(), p.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// A call that timed out while nobody polled is reported to the other side now.
	s.finishCall(w, r, p, c, ds, len(ds) > 0)
}

func (s *Server) handleReceivedCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	c, ds, err := s.store.ReceivedCall(r.Context(), p.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.finishCall(w, r, p, c, ds, c.Live())
}

func (s *Server) handleAcceptCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	var req struct {
		GB       []byte          `json:"g_b"`
		Protocol json.RawMessage `json:"protocol"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.GB) == 0 || len(req.GB) > 512 {
		writeError(w, http.StatusBadRequest, "invalid_call", "g_b is required")
		return
	}
	current, _, err := s.store.GetCall(r.Context(), p.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if current.CalleeID != p.UserID || current.State != "requested" {
		s.fail(w, r, store.ErrCallState)
		return
	}
	agreed, ok := agreeProtocol(current.Protocol, req.Protocol)
	if !ok {
		writeError(w, http.StatusBadRequest, "version_outdated", "the two apps have no call version in common")
		return
	}
	c, ds, err := s.store.AcceptCall(r.Context(), p.UserID, id, req.GB, agreed)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.finishCall(w, r, p, c, ds, true)
}

func (s *Server) handleConfirmCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	var req struct {
		GA             []byte          `json:"g_a"`
		KeyFingerprint int64           `json:"key_fingerprint"`
		Protocol       json.RawMessage `json:"protocol"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.GA) == 0 || len(req.GA) > 512 {
		writeError(w, http.StatusBadRequest, "invalid_call", "g_a is required")
		return
	}
	c, ds, err := s.store.ConfirmCall(r.Context(), p.UserID, id, req.GA, req.KeyFingerprint, validProtocol(req.Protocol))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.finishCall(w, r, p, c, ds, true)
}

var callReasons = map[string]bool{"missed": true, "disconnect": true, "hangup": true, "busy": true}

func (s *Server) handleDiscardCall(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	var req struct {
		Reason   string `json:"reason"`
		Duration int    `json:"duration"`
	}
	if !decode(w, r, &req) {
		return
	}
	req.Reason = strings.ToLower(req.Reason)
	if !callReasons[req.Reason] {
		req.Reason = "hangup"
	}
	if req.Duration < 0 || req.Duration > 24*3600 {
		req.Duration = 0
	}
	c, ds, err := s.store.DiscardCall(r.Context(), p.UserID, id, req.Reason, req.Duration)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.finishCall(w, r, p, c, ds, true)
}

type callProtocol struct {
	UDPP2P          bool     `json:"udp_p2p"`
	UDPReflector    bool     `json:"udp_reflector"`
	MinLayer        int      `json:"min_layer"`
	MaxLayer        int      `json:"max_layer"`
	LibraryVersions []string `json:"library_versions"`
}

// Versions in the order we prefer them; the media library needs exactly one that both sides support.
var versionPreference = []string{"5.0.0", "2.7.7", "9.0.0", "8.0.0", "7.0.0", "10.0.0", "11.0.0", "12.0.0", "13.0.0"}

// agreeProtocol merges the caller's and callee's protocol into the one the call will use.
func agreeProtocol(caller, callee json.RawMessage) (json.RawMessage, bool) {
	var a, b callProtocol
	if json.Unmarshal(caller, &a) != nil || json.Unmarshal(callee, &b) != nil {
		return nil, false
	}
	common := map[string]bool{}
	for _, v := range a.LibraryVersions {
		common[v] = true
	}
	chosen := ""
	have := map[string]bool{}
	for _, v := range b.LibraryVersions {
		have[v] = common[v]
	}
	for _, v := range versionPreference {
		if have[v] {
			chosen = v
			break
		}
	}
	if chosen == "" {
		return nil, false
	}
	out := callProtocol{
		UDPP2P: a.UDPP2P && b.UDPP2P, UDPReflector: a.UDPReflector && b.UDPReflector,
		MinLayer: max(a.MinLayer, b.MinLayer), MaxLayer: min(a.MaxLayer, b.MaxLayer), LibraryVersions: []string{chosen},
	}
	if out.MinLayer > out.MaxLayer {
		return nil, false
	}
	raw, _ := json.Marshal(out)
	return raw, true
}

// handleCallSignal relays opaque signaling data (offers, ICE candidates) to the other party of a live call.
func (s *Server) handleCallSignal(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id, ok := callID(w, r)
	if !ok {
		return
	}
	var req struct {
		Data []byte `json:"data"`
	}
	if !decode(w, r, &req) {
		return
	}
	if len(req.Data) == 0 || len(req.Data) > 64*1024 {
		writeError(w, http.StatusBadRequest, "invalid_call", "data must be 1 byte to 64 KB")
		return
	}
	other, err := s.store.CallOther(r.Context(), p.UserID, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	payload, _ := json.Marshal(map[string]any{"type": "call_signal", "call_id": id, "data": req.Data})
	s.hub.Publish(other, payload, "")
	w.WriteHeader(http.StatusNoContent)
}

func init() {
	// Fail at start-up, not on the first call, if the prime constant was mistyped.
	p, ok := new(big.Int).SetString(dhPrimeHex, 16)
	if !ok || p.BitLen() != 2048 || !p.ProbablyPrime(20) || !new(big.Int).Rsh(p, 1).ProbablyPrime(20) || new(big.Int).Mod(p, big.NewInt(3)).Int64() != 2 {
		panic(errors.New("httpapi: dhPrimeHex is not a 2048-bit safe prime with p mod 3 = 2"))
	}
}
