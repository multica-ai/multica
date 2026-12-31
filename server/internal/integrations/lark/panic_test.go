package lark

import (
	"context"
	"testing"
	"time"
)

type enricherFunc func(InboundMessage) InboundMessage

func (f enricherFunc) Enrich(_ context.Context, msg InboundMessage, _ InstallationCredentials) InboundMessage {
	return f(msg)
}

// A frame that panics while it is decoded, enriched or handled is ACKed, since
// Lark answers a NACK with the same frame, and the next frame is handled on the
// same connection.
func TestWSConnectorSkipsFrameThatPanics(t *testing.T) {
	t.Parallel()
	conn := newFakeWSConn()
	c := quietConnector(t, conn, FrameDecoderFunc(func(payload []byte, _ Installation) (InboundMessage, bool, error) {
		if string(payload) == "decode" {
			panic("decode")
		}
		return InboundMessage{EventID: string(payload), MessageID: string(payload)}, true, nil
	}), time.Hour)
	c.cfg.Enricher = enricherFunc(func(msg InboundMessage) InboundMessage {
		if msg.EventID == "enrich" {
			panic("enrich")
		}
		return msg
	})
	handled := make(chan string, 4)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- c.Run(ctx, Installation{AppID: "test_app"}, func(_ context.Context, msg InboundMessage) (DispatchResult, error) {
			if msg.EventID == "handle" {
				panic("handle")
			}
			handled <- msg.EventID
			return DispatchResult{}, nil
		})
	}()
	for _, payload := range []string{"decode", "enrich", "handle", "good"} {
		pushDataFrame(conn, []byte(payload), payload)
	}

	select {
	case got := <-handled:
		if got != "good" {
			t.Fatalf("handled %q, want good", got)
		}
	case err := <-done:
		t.Fatalf("Run returned early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("the frame after the panics was not handled")
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(conn.snapshot()) < 4 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	cancel()
	<-done
	writes := conn.snapshot()
	if len(writes) != 4 {
		t.Fatalf("ACK frames = %d, want 4", len(writes))
	}
	for i, w := range writes {
		f, err := UnmarshalFrame(w)
		if err != nil {
			t.Fatal(err)
		}
		if !contains(string(f.Payload), `"code":200`) {
			t.Errorf("frame %d was not ACKed: %s", i, f.Payload)
		}
	}
}

// Receipt evidence is recorded before the message is handled. A panic there
// costs the evidence only, and the next message tries again.
func TestWSReceiptPanicStillHandlesAndAcksMessage(t *testing.T) {
	t.Parallel()
	conn := newFakeWSConn()
	msg := receiptMessage()
	c := quietConnector(t, conn, FrameDecoderFunc(func([]byte, Installation) (InboundMessage, bool, error) {
		return msg, true, nil
	}), time.Hour)
	records := 0
	c.cfg.InboundVerifier = receiptVerifierFunc(func(context.Context, Installation, InboundMessage) error {
		records++
		panic("receipt")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	pushDataFrame(conn, []byte("1"), "1")
	pushDataFrame(conn, []byte("2"), "2")
	handled := 0
	if err := c.Run(ctx, Installation{AppID: msg.AppID}, func(context.Context, InboundMessage) (DispatchResult, error) {
		handled++
		if handled == 2 {
			cancel()
		}
		return DispatchResult{}, nil
	}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if acks := len(conn.snapshot()); records != 2 || handled != 2 || acks != 2 {
		t.Fatalf("records/handled/ACKs = %d/%d/%d, want 2 each", records, handled, acks)
	}
}
