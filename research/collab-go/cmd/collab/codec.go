package main

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"time"
)

// CodecPool runs the editor's Markdown codec (packages/views/editor/schema/
// codec.ts, unchanged) in separate Node processes. Every call carries the
// document's Yjs state and gets back Markdown and/or a Yjs update, so the
// workers hold nothing between calls: any worker can serve any document,
// a slow conversion occupies one worker instead of the sync loop, and a
// stuck worker is killed and replaced.
type CodecPool struct {
	cmd     []string
	dir     string
	timeout time.Duration
	free    chan *codecWorker
	nextID  atomic.Uint64
	log     *slog.Logger
	// Stats.
	calls, slow atomic.Int64
}

type codecWorker struct {
	proc  *exec.Cmd
	stdin io.WriteCloser
	out   *bufio.Reader
	mu    sync.Mutex
}

func NewCodecPool(size int, cmd []string, dir string, timeout time.Duration, log *slog.Logger) (*CodecPool, error) {
	p := &CodecPool{cmd: cmd, dir: dir, timeout: timeout, free: make(chan *codecWorker, size), log: log}
	for i := 0; i < size; i++ {
		w, err := p.spawn()
		if err != nil {
			return nil, err
		}
		p.free <- w
	}
	return p, nil
}

func (p *CodecPool) spawn() (*codecWorker, error) {
	c := exec.Command(p.cmd[0], p.cmd[1:]...)
	c.Dir = p.dir
	c.Stderr = os.Stderr
	stdin, err := c.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := c.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := c.Start(); err != nil {
		return nil, err
	}
	w := &codecWorker{proc: c, stdin: stdin, out: bufio.NewReaderSize(stdout, 1<<20)}
	// The worker says "ready" once the codec is built.
	var ready map[string]any
	if err := w.read(&ready); err != nil {
		return nil, fmt.Errorf("codec worker did not start: %w", err)
	}
	return w, nil
}

func (w *codecWorker) write(v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(body)))
	if _, err := w.stdin.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.stdin.Write(body)
	return err
}

func (w *codecWorker) read(v any) error {
	var hdr [4]byte
	if _, err := io.ReadFull(w.out, hdr[:]); err != nil {
		return err
	}
	body := make([]byte, binary.BigEndian.Uint32(hdr[:]))
	if _, err := io.ReadFull(w.out, body); err != nil {
		return err
	}
	return json.Unmarshal(body, v)
}

var ErrCodecTimeout = errors.New("codec call timed out")

// Call sends one request and decodes the reply into out. It waits for a
// free worker; the wait counts toward nothing but the caller's own latency.
func (p *CodecPool) Call(op string, req map[string]any, out any) error {
	w := <-p.free
	req["op"] = op
	req["id"] = p.nextID.Add(1)
	start := time.Now()
	type result struct {
		raw json.RawMessage
		err error
	}
	done := make(chan result, 1)
	go func() {
		if err := w.write(req); err != nil {
			done <- result{err: err}
			return
		}
		var raw json.RawMessage
		err := w.read(&raw)
		done <- result{raw: raw, err: err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(p.timeout):
		r.err = ErrCodecTimeout
	}
	p.calls.Add(1)
	if d := time.Since(start); d > 200*time.Millisecond {
		p.slow.Add(1)
		p.log.Info("slow codec call", "op", op, "ms", d.Milliseconds())
	}
	if r.err != nil {
		// A worker that failed or hung is replaced; its call fails.
		_ = w.proc.Process.Kill()
		_ = w.proc.Wait()
		go func() {
			for {
				nw, err := p.spawn()
				if err == nil {
					p.free <- nw
					return
				}
				p.log.Error("respawn codec worker", "error", err)
				time.Sleep(time.Second)
			}
		}()
		return r.err
	}
	p.free <- w
	var envelope struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(r.raw, &envelope); err == nil && envelope.Error != "" {
		return fmt.Errorf("codec %s: %s", op, envelope.Error)
	}
	return json.Unmarshal(r.raw, out)
}

func (p *CodecPool) Close() {
	for {
		select {
		case w := <-p.free:
			_ = w.stdin.Close()
			_ = w.proc.Process.Kill()
		default:
			return
		}
	}
}
