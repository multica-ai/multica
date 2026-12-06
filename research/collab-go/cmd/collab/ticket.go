package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Actor is who a ticket speaks for.
type Actor struct {
	Type string `json:"type"`
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

func (a Actor) Key() string { return a.Type + ":" + a.ID }

// Ticket is what the Go API vouches for (server/internal/collab/ticket.go).
type Ticket struct {
	Document    string
	WorkspaceID string
	Actor       Actor
	ReadOnly    bool
	ExpiresAt   time.Time
	IssuedAt    time.Time
}

type ticketPayload struct {
	D   string `json:"d"`
	W   string `json:"w"`
	T   string `json:"t"`
	I   string `json:"i"`
	N   string `json:"n"`
	RO  bool   `json:"ro"`
	Exp int64  `json:"exp"`
	Iat *int64 `json:"iat,omitempty"`
}

const ticketTTL = 5 * time.Minute

// verifyTicket checks `<base64url JSON>.<base64url HMAC-SHA256>`, the same
// format apps/collab/src/ticket.ts accepts.
func verifyTicket(token, secret string, now time.Time) (Ticket, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Ticket{}, errors.New("malformed ticket")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(parts[0]))
	expected := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(parts[1])) {
		return Ticket{}, errors.New("bad ticket signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Ticket{}, errors.New("malformed ticket")
	}
	var p ticketPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return Ticket{}, errors.New("malformed ticket")
	}
	exp := time.Unix(p.Exp, 0)
	if exp.Before(now) {
		return Ticket{}, errors.New("ticket expired")
	}
	if p.T != "member" && p.T != "agent" {
		return Ticket{}, errors.New("bad ticket actor")
	}
	iat := exp.Add(-ticketTTL)
	if p.Iat != nil {
		iat = time.UnixMilli(*p.Iat)
	}
	return Ticket{
		Document:    p.D,
		WorkspaceID: p.W,
		Actor:       Actor{Type: p.T, ID: p.I, Name: p.N},
		ReadOnly:    p.RO,
		ExpiresAt:   exp,
		IssuedAt:    iat,
	}, nil
}

// parseToken accepts `{"ticket": "...", "epoch": "..."}` or a bare ticket.
func parseToken(token string) (ticket, epoch string, err error) {
	if !strings.HasPrefix(token, "{") {
		return token, "", nil
	}
	var v struct {
		Ticket *string `json:"ticket"`
		Epoch  any     `json:"epoch"`
	}
	if err := json.Unmarshal([]byte(token), &v); err != nil || v.Ticket == nil {
		return "", "", errors.New("malformed token")
	}
	if s, ok := v.Epoch.(string); ok {
		epoch = s
	}
	return *v.Ticket, epoch, nil
}
