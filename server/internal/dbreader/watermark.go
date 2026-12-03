package dbreader

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// Watermark routing lets a read the client may refetch right after a write use
// the replica without serving the client data older than that write.
//
// Every write response and realtime event carries the server time it was sent,
// which is after its transaction committed. The client sends back the newest
// such time it has seen (its watermark). The replica may serve the read only
// when it is known to hold every commit up to that watermark. A client learns
// of a write only after it is sent, and its request arrives a round trip later,
// so a replica that lags less than that round trip qualifies however many
// writes happen meanwhile; writes the client has not seen do not matter to it.

// WatermarkMode decides what a qualifying read does.
type WatermarkMode string

const (
	// WatermarkShadow records each decision but keeps every read on primary,
	// to measure how much traffic would move before enabling it.
	WatermarkShadow WatermarkMode = "shadow"
	// WatermarkEnforce routes qualifying reads to the replica.
	WatermarkEnforce WatermarkMode = "enforce"
)

// ParseWatermarkMode accepts "shadow" and "enforce"; anything else is shadow.
func ParseWatermarkMode(raw string) (WatermarkMode, bool) {
	switch mode := WatermarkMode(strings.ToLower(strings.TrimSpace(raw))); mode {
	case "", WatermarkShadow:
		return WatermarkShadow, true
	case WatermarkEnforce:
		return WatermarkEnforce, true
	default:
		return WatermarkShadow, false
	}
}

// WatermarkDecision explains why a read did or did not qualify.
type WatermarkDecision string

const (
	DecisionReplicaFresh    WatermarkDecision = "replica_fresh"
	DecisionReplicaBehind   WatermarkDecision = "replica_behind"
	DecisionProgressUnknown WatermarkDecision = "progress_unknown"
	DecisionNoWatermark     WatermarkDecision = "no_watermark"
)

// ProgressSource reports how far the replica has caught up; ReplicaProgress
// implements it.
type ProgressSource interface {
	CaughtUpTo() (time.Time, bool)
}

// WatermarkRecorder counts decisions; the metrics sink implements it.
type WatermarkRecorder interface {
	RecordWatermarkDecision(business, decision string)
}

// WatermarkGate turns a request's watermark into a read consistency.
type WatermarkGate struct {
	progress ProgressSource
	mode     WatermarkMode
	recorder WatermarkRecorder
}

func NewWatermarkGate(progress ProgressSource, mode WatermarkMode, recorder WatermarkRecorder) *WatermarkGate {
	return &WatermarkGate{progress: progress, mode: mode, recorder: recorder}
}

// Consistency returns EventualConsistency only in enforce mode, and only when
// the replica holds every commit up to readAfter (Unix milliseconds). A missing
// or malformed watermark, such as from a client that does not send one, keeps
// the read on primary. A nil gate means no replica is configured.
func (g *WatermarkGate) Consistency(business Business, readAfter string) Consistency {
	if g == nil {
		return StrongConsistency
	}
	decision := g.decide(readAfter)
	if g.recorder != nil {
		g.recorder.RecordWatermarkDecision(business.metricLabel(), string(decision))
	}
	if decision == DecisionReplicaFresh && g.mode == WatermarkEnforce {
		return EventualConsistency
	}
	return StrongConsistency
}

func (g *WatermarkGate) decide(readAfter string) WatermarkDecision {
	ms, err := strconv.ParseInt(strings.TrimSpace(readAfter), 10, 64)
	if err != nil || ms < 0 {
		return DecisionNoWatermark
	}
	caughtUpTo, ok := g.progress.CaughtUpTo()
	if !ok {
		return DecisionProgressUnknown
	}
	if caughtUpTo.Before(time.UnixMilli(ms)) {
		return DecisionReplicaBehind
	}
	return DecisionReplicaFresh
}

type readAfterKey struct{}

// WithReadAfter carries a request's watermark to the reads it makes.
func WithReadAfter(ctx context.Context, readAfter string) context.Context {
	return context.WithValue(ctx, readAfterKey{}, readAfter)
}

// ReadAfter returns the watermark WithReadAfter stored, or "".
func ReadAfter(ctx context.Context) string {
	readAfter, _ := ctx.Value(readAfterKey{}).(string)
	return readAfter
}

// WithoutReadAfter drops the watermark, for a read shared by several requests
// whose watermarks may differ; it then stays on primary.
func WithoutReadAfter(ctx context.Context) context.Context {
	return context.WithValue(ctx, readAfterKey{}, "")
}
