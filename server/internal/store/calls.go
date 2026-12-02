package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// A ringing call is dropped as missed after this long without an answer.
const RingTimeout = 90 * time.Second

// Calls stuck in a live state for longer than this (crashed clients) no longer block new calls.
const staleCall = 6 * time.Hour

var (
	ErrCallNotFound = errors.New("call not found")
	ErrCallState    = errors.New("call is not in a state that allows this")
	ErrCallBusy     = errors.New("user is busy")
)

// Call is the signaling record of one voice or video call. The DH values are opaque bytes to the server.
type Call struct {
	ID             int64           `json:"id"`
	CallerID       int64           `json:"caller_id"`
	CalleeID       int64           `json:"callee_id"`
	State          string          `json:"state"` // requested, accepted, confirmed, discarded
	Video          bool            `json:"video"`
	GAHash         []byte          `json:"g_a_hash,omitempty"`
	GB             []byte          `json:"g_b,omitempty"`
	GA             []byte          `json:"g_a,omitempty"`
	KeyFingerprint int64           `json:"key_fingerprint,omitempty"`
	Protocol       json.RawMessage `json:"protocol"`
	Date           int64           `json:"date"`
	ReceiveDate    int64           `json:"receive_date,omitempty"`
	StartDate      int64           `json:"start_date,omitempty"`
	Reason         string          `json:"reason,omitempty"`
	Duration       int             `json:"duration,omitempty"`
}

const callCols = `id, caller_id, callee_id, state, video, g_a_hash, g_b, g_a, COALESCE(key_fingerprint, 0), protocol,
	created_at, received_at, confirmed_at, reason, duration`

func scanCall(row pgx.Row) (Call, error) {
	var c Call
	var created time.Time
	var received, confirmed *time.Time
	err := row.Scan(&c.ID, &c.CallerID, &c.CalleeID, &c.State, &c.Video, &c.GAHash, &c.GB, &c.GA, &c.KeyFingerprint, &c.Protocol,
		&created, &received, &confirmed, &c.Reason, &c.Duration)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrCallNotFound
	}
	c.Date = created.Unix()
	if received != nil {
		c.ReceiveDate = received.Unix()
	}
	if confirmed != nil {
		c.StartDate = confirmed.Unix()
	}
	return c, err
}

// ForViewer strips what the other party must not get: the caller never sees g_a back and only the caller gets g_b.
func (c Call) ForViewer(viewer int64) Call {
	if viewer != c.CallerID {
		c.GB = nil
	}
	if viewer == c.CallerID {
		c.GA = nil
	}
	return c
}

func (c Call) Live() bool { return c.State != "discarded" }

func (c Call) Other(viewer int64) int64 {
	if viewer == c.CallerID {
		return c.CalleeID
	}
	return c.CallerID
}

// expireLocked turns a call nobody answered in time into a missed one.
func (s *Store) expireIfStale(ctx context.Context, tx pgx.Tx, c Call) (Call, []Delivery, error) {
	age := time.Since(time.Unix(c.Date, 0))
	if c.State == "requested" && age > RingTimeout {
		return s.endCall(ctx, tx, c, "missed", 0)
	}
	return c, nil, nil
}

func (s *Store) lockCall(ctx context.Context, tx pgx.Tx, id, viewer int64) (Call, []Delivery, error) {
	c, err := scanCall(tx.QueryRow(ctx, `SELECT `+callCols+` FROM calls WHERE id = $1 FOR UPDATE`, id))
	if err != nil {
		return c, nil, err
	}
	if c.CallerID != viewer && c.CalleeID != viewer {
		return c, nil, ErrCallNotFound
	}
	return s.expireIfStale(ctx, tx, c)
}

// endCall marks the call discarded and leaves a service message in the chat of both parties.
func (s *Store) endCall(ctx context.Context, tx pgx.Tx, c Call, reason string, duration int) (Call, []Delivery, error) {
	if !c.Live() {
		return c, nil, nil
	}
	if _, err := tx.Exec(ctx, `UPDATE calls SET state = 'discarded', reason = $2, duration = $3, ended_at = now() WHERE id = $1`, c.ID, reason, duration); err != nil {
		return c, nil, err
	}
	c.State, c.Reason, c.Duration = "discarded", reason, duration
	chatID, err := getOrCreatePrivateChat(ctx, tx, c.CallerID, c.CalleeID)
	if err != nil {
		return c, nil, err
	}
	ds, _, err := deliver(ctx, tx, outMsg{chatID: chatID, chatType: chatPrivate, sender: c.CallerID, recipients: []int64{c.CallerID, c.CalleeID},
		service: &ServiceAction{Type: "phone_call", Reason: reason, Duration: duration, Video: c.Video}})
	return c, ds, err
}

func busyWith(ctx context.Context, tx pgx.Tx, users ...int64) (bool, error) {
	var busy bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM calls WHERE state <> 'discarded' AND created_at > now() - $2::interval
			AND (caller_id = ANY($1) OR callee_id = ANY($1))
			AND NOT (state = 'requested' AND created_at < now() - $3::interval))`,
		users, staleCall.String(), RingTimeout.String()).Scan(&busy)
	return busy, err
}

// CreateCall starts a call. When either side is already in a call it is stored as discarded (busy).
func (s *Store) CreateCall(ctx context.Context, caller, callee int64, gAHash []byte, protocol json.RawMessage, video bool) (Call, []Delivery, error) {
	if caller == callee {
		return Call{}, nil, ErrSelfMessage
	}
	ok, err := s.userExists(ctx, callee)
	if err != nil {
		return Call{}, nil, err
	}
	if !ok {
		return Call{}, nil, ErrUserNotFound
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Call{}, nil, err
	}
	defer tx.Rollback(ctx)
	// Serialize call creation for the two people so two calls cannot both find them free.
	for _, id := range sortedPair(caller, callee) {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, id); err != nil {
			return Call{}, nil, err
		}
	}
	busy, err := busyWith(ctx, tx, caller, callee)
	if err != nil {
		return Call{}, nil, err
	}
	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO calls (caller_id, callee_id, state, video, g_a_hash, protocol)
		VALUES ($1, $2, 'requested', $3, $4, $5) RETURNING id`, caller, callee, video, gAHash, protocol).Scan(&id); err != nil {
		return Call{}, nil, err
	}
	c, err := scanCall(tx.QueryRow(ctx, `SELECT `+callCols+` FROM calls WHERE id = $1`, id))
	if err != nil {
		return c, nil, err
	}
	var ds []Delivery
	if busy {
		if c, ds, err = s.endCall(ctx, tx, c, "busy", 0); err != nil {
			return c, nil, err
		}
	}
	return c, ds, tx.Commit(ctx)
}

func sortedPair(a, b int64) [2]int64 {
	if a < b {
		return [2]int64{a, b}
	}
	return [2]int64{b, a}
}

// GetCall returns a call one of whose parties is the viewer.
func (s *Store) GetCall(ctx context.Context, viewer, id int64) (Call, []Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Call{}, nil, err
	}
	defer tx.Rollback(ctx)
	c, ds, err := s.lockCall(ctx, tx, id, viewer)
	if err != nil {
		return c, nil, err
	}
	return c, ds, tx.Commit(ctx)
}

// ReceivedCall records that the callee's device is ringing.
func (s *Store) ReceivedCall(ctx context.Context, callee, id int64) (Call, []Delivery, error) {
	return s.transition(ctx, callee, id, func(c Call) error {
		if c.CalleeID != callee || c.State != "requested" {
			return ErrCallState
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx, c Call) (Call, []Delivery, error) {
		if c.ReceiveDate == 0 {
			if _, err := tx.Exec(ctx, `UPDATE calls SET received_at = now() WHERE id = $1`, c.ID); err != nil {
				return c, nil, err
			}
			c.ReceiveDate = time.Now().Unix()
		}
		return c, nil, nil
	})
}

func (s *Store) AcceptCall(ctx context.Context, callee, id int64, gB []byte, protocol json.RawMessage) (Call, []Delivery, error) {
	return s.transition(ctx, callee, id, func(c Call) error {
		if c.CalleeID != callee || c.State != "requested" {
			return ErrCallState
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx, c Call) (Call, []Delivery, error) {
		if _, err := tx.Exec(ctx, `UPDATE calls SET state = 'accepted', g_b = $2, protocol = $3, accepted_at = now() WHERE id = $1`, c.ID, gB, protocol); err != nil {
			return c, nil, err
		}
		c.State, c.GB, c.Protocol = "accepted", gB, protocol
		return c, nil, nil
	})
}

func (s *Store) ConfirmCall(ctx context.Context, caller, id int64, gA []byte, fingerprint int64, protocol json.RawMessage) (Call, []Delivery, error) {
	return s.transition(ctx, caller, id, func(c Call) error {
		if c.CallerID != caller || c.State != "accepted" {
			return ErrCallState
		}
		return nil
	}, func(ctx context.Context, tx pgx.Tx, c Call) (Call, []Delivery, error) {
		if _, err := tx.Exec(ctx, `UPDATE calls SET state = 'confirmed', g_a = $2, key_fingerprint = $3, protocol = $4, confirmed_at = now() WHERE id = $1`, c.ID, gA, fingerprint, protocol); err != nil {
			return c, nil, err
		}
		c.State, c.GA, c.KeyFingerprint, c.Protocol, c.StartDate = "confirmed", gA, fingerprint, protocol, time.Now().Unix()
		return c, nil, nil
	})
}

// DiscardCall ends the call for both parties; discarding an ended call returns it unchanged.
func (s *Store) DiscardCall(ctx context.Context, actor, id int64, reason string, duration int) (Call, []Delivery, error) {
	return s.transition(ctx, actor, id, func(Call) error { return nil }, func(ctx context.Context, tx pgx.Tx, c Call) (Call, []Delivery, error) {
		return s.endCall(ctx, tx, c, reason, duration)
	})
}

func (s *Store) transition(ctx context.Context, viewer, id int64, check func(Call) error, apply func(context.Context, pgx.Tx, Call) (Call, []Delivery, error)) (Call, []Delivery, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Call{}, nil, err
	}
	defer tx.Rollback(ctx)
	c, ds, err := s.lockCall(ctx, tx, id, viewer)
	if err != nil {
		return c, nil, err
	}
	if !c.Live() {
		// An expired or already ended call: report its final state instead of failing the request.
		return c, ds, tx.Commit(ctx)
	}
	if err := check(c); err != nil {
		return c, nil, err
	}
	if c, ds, err = apply(ctx, tx, c); err != nil {
		return c, nil, err
	}
	return c, ds, tx.Commit(ctx)
}

// CallOther returns the other party of a live call the viewer is in, for relaying signaling data.
func (s *Store) CallOther(ctx context.Context, viewer, id int64) (int64, error) {
	var caller, callee int64
	var state string
	err := s.pool.QueryRow(ctx, `SELECT caller_id, callee_id, state FROM calls WHERE id = $1`, id).Scan(&caller, &callee, &state)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (state == "discarded" || (caller != viewer && callee != viewer))) {
		return 0, ErrCallNotFound
	}
	if err != nil {
		return 0, err
	}
	if caller == viewer {
		return callee, nil
	}
	return caller, nil
}

// PendingCallFor returns the ringing call waiting for the user, if any, so a reconnecting device can ring.
func (s *Store) PendingCallFor(ctx context.Context, callee int64) (*Call, error) {
	c, err := scanCall(s.pool.QueryRow(ctx, `
		SELECT `+callCols+` FROM calls WHERE callee_id = $1 AND state = 'requested' AND created_at > now() - $2::interval
		ORDER BY id DESC LIMIT 1`, callee, RingTimeout.String()))
	if errors.Is(err, ErrCallNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &c, nil
}
