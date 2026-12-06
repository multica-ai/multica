package main

import (
	"encoding/json"
	"errors"
)

var errShort = errors.New("short buffer")

func writeVarUint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func readVarUint(b []byte) (uint64, int, error) {
	var v uint64
	var shift uint
	for i, c := range b {
		if shift > 63 {
			return 0, 0, errors.New("varuint overflow")
		}
		v |= uint64(c&0x7f) << shift
		if c < 0x80 {
			return v, i + 1, nil
		}
		shift += 7
	}
	return 0, 0, errShort
}

func writeVarString(b []byte, s string) []byte {
	b = writeVarUint(b, uint64(len(s)))
	return append(b, s...)
}

func readVarString(b []byte) (string, int, error) {
	n, k, err := readVarUint(b)
	if err != nil {
		return "", 0, err
	}
	if uint64(len(b)-k) < n {
		return "", 0, errShort
	}
	return string(b[k : k+int(n)]), k + int(n), nil
}

// awarenessEntry is one client of a y-protocols awareness update.
type awarenessEntry struct {
	ClientID uint64
	Clock    uint64
	State    string // JSON; "null" removes the client
}

func decodeAwareness(b []byte) ([]awarenessEntry, error) {
	count, k, err := readVarUint(b)
	if err != nil {
		return nil, err
	}
	b = b[k:]
	if count > 1<<16 {
		return nil, errors.New("too many awareness entries")
	}
	out := make([]awarenessEntry, 0, count)
	for i := uint64(0); i < count; i++ {
		id, k1, err := readVarUint(b)
		if err != nil {
			return nil, err
		}
		clock, k2, err := readVarUint(b[k1:])
		if err != nil {
			return nil, err
		}
		state, k3, err := readVarString(b[k1+k2:])
		if err != nil {
			return nil, err
		}
		b = b[k1+k2+k3:]
		out = append(out, awarenessEntry{ClientID: id, Clock: clock, State: state})
	}
	return out, nil
}

func encodeAwareness(entries []awarenessEntry) []byte {
	b := writeVarUint(nil, uint64(len(entries)))
	for _, e := range entries {
		b = writeVarUint(b, e.ClientID)
		b = writeVarUint(b, e.Clock)
		b = writeVarString(b, e.State)
	}
	return b
}

// withIdentity replaces the user's id, name and kind in a client's
// awareness state with the ticket's, keeping what else it says (color,
// cursor). A state without "user" is left alone.
func withIdentity(state string, actor Actor) string {
	if state == "null" {
		return state
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(state), &m); err != nil {
		return "{}"
	}
	raw, ok := m["user"]
	if !ok {
		return state
	}
	user := map[string]any{}
	_ = json.Unmarshal(raw, &user)
	user["id"], user["name"], user["kind"] = actor.ID, actor.Name, actor.Type
	m["user"], _ = json.Marshal(user)
	out, _ := json.Marshal(m)
	return string(out)
}
