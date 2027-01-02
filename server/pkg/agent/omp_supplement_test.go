package agent

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/synctest"
)

func TestOmpSteerReceipt(t *testing.T) {
	const ack = `{"id":"steer-1","type":"response","command":"steer","success":true}`
	for _, order := range []string{"ack first", "message first", "rejected", "timeout", "end race", "cancel"} {
		t.Run(order, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, w := io.Pipe()
				defer r.Close()
				defer w.Close()
				s := newPiSupplementSession(w)
				s.ompMode = make(chan struct{}, 1)
				defer s.stop()
				if s.ready() || !errors.Is(s.send(t.Context(), "too early"), ErrSupplementTurnEnded) {
					t.Fatal("accepted input before agent_start")
				}
				s.observe([]byte(`{"type":"agent_start"}`))
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				result := make(chan error, 1)
				go func() { result <- s.send(ctx, "correction") }()
				if _, err := bufio.NewReader(r).ReadBytes('\n'); err != nil {
					t.Fatal(err)
				}
				message := []byte(`{"type":"message_start","message":{"role":"user","steering":true,"content":"correction"}}`)
				if order == "message first" {
					s.observe(message)
				} else if order != "rejected" && order != "timeout" {
					s.observe([]byte(ack))
				}
				s.observe([]byte(`{"id":"steer-9","type":"response","command":"steer","success":true}`))
				s.observe(piTestQueue(t, "unrelated"))
				s.observe(piTestUserMessage(t, "correction"))
				s.observe([]byte(`{"type":"message_start","message":{"role":"user","steering":true,"content":"unrelated"}}`))
				synctest.Wait()
				select {
				case err := <-result:
					t.Fatalf("premature receipt: %v", err)
				default:
				}
				var want error
				switch order {
				case "ack first":
					s.observe(message)
				case "message first":
					s.observe([]byte(ack))
				case "rejected":
					s.observe([]byte(`{"id":"steer-1","type":"response","command":"steer","success":false,"error":"refused"}`))
					if err := <-result; err == nil || !strings.Contains(err.Error(), "refused") {
						t.Fatalf("rejection: %v", err)
					}
					return
				case "timeout":
					want = context.DeadlineExceeded
				case "cancel":
					cancel()
					want = context.Canceled
				case "end race":
					s.observe([]byte(`{"type":"agent_end","yielded":true}`))
					s.observe(message)
					if s.ready() || !errors.Is(s.send(t.Context(), "late"), ErrSupplementTurnEnded) {
						t.Fatal("accepted input after agent_end")
					}
					want = ErrSupplementTurnEnded
				}
				if err := <-result; !errors.Is(err, want) {
					t.Fatalf("got %v, want %v", err, want)
				}
			})
		})
	}
}
