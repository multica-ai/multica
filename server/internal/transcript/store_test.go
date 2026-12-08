package transcript

import (
	"bytes"
	"context"
	"io"
	"sync"
	"testing"
	"time"
)

type memStorage struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func (m *memStorage) Upload(_ context.Context, key string, data []byte, _, _ string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blobs == nil {
		m.blobs = make(map[string][]byte)
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	m.blobs[key] = cp
	return "mem://" + key, nil
}
func (m *memStorage) Delete(_ context.Context, key string) {
	m.mu.Lock()
	delete(m.blobs, key)
	m.mu.Unlock()
}
func (m *memStorage) DeleteObject(_ context.Context, key string) error { m.Delete(context.Background(), key); return nil }
func (m *memStorage) DeleteKeys(_ context.Context, keys []string) {
	for _, k := range keys {
		m.Delete(context.Background(), k)
	}
}
func (m *memStorage) KeyFromURL(u string) string { return u }
func (m *memStorage) ObjectURL(k string) string  { return "mem://" + k }
func (m *memStorage) CdnDomain() string          { return "" }
func (m *memStorage) GetReader(_ context.Context, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return io.NopCloser(bytes.NewReader(m.blobs[key])), nil
}

func strPtr(s string) *string { return &s }

func TestStoreCoalesceAndFlushRoundTrip(t *testing.T) {
	s := NewStore()
	st := &memStorage{}

	emitted := s.Append("task-1", []Message{
		{Seq: 1, Type: "text", Content: strPtr("Hello ")},
		{Seq: 2, Type: "text", Content: strPtr("world!")},
		{Seq: 3, Type: "tool_use", Tool: strPtr("bash")},
	})
	if len(emitted) != 3 {
		t.Fatalf("expected 3 live emitted frames, got %d", len(emitted))
	}

	// Stored buffer should coalesce seq 1+2 into 1 semantic text block + 1 tool_use = 2 stored blocks.
	live := s.LiveMessages("task-1", 0)
	if len(live) != 2 {
		t.Fatalf("expected 2 coalesced stored messages, got %d", len(live))
	}
	if live[0].Content == nil || *live[0].Content != "Hello world!" {
		t.Fatalf("unexpected coalesced content: %v", live[0].Content)
	}

	key, count, err := s.FlushToStorage(context.Background(), "task-1", st, true)
	if err != nil {
		t.Fatalf("flush failed: %v", err)
	}
	if key != "transcripts/task-1.ndjson.gz" || count != 2 {
		t.Fatalf("unexpected flush result key=%q count=%d", key, count)
	}
	if len(s.LiveMessages("task-1", 0)) != 0 {
		t.Fatalf("expected live buffer evicted after release=true")
	}

	loaded, err := LoadFromStorage(context.Background(), st, key, 0)
	if err != nil {
		t.Fatalf("load failed: %v", err)
	}
	if len(loaded) != 2 || *loaded[0].Content != "Hello world!" || *loaded[1].Tool != "bash" {
		t.Fatalf("round-trip mismatch: %+v", loaded)
	}

	// Status fast-path TTL check
	s.SetTaskStatus("task-2", "running", 50*time.Millisecond)
	if st, ok := s.GetTaskStatus("task-2"); !ok || st != "running" {
		t.Fatalf("expected cached running status")
	}
	s.InvalidateTask("task-2")
	if _, ok := s.GetTaskStatus("task-2"); ok {
		t.Fatalf("expected invalidated status")
	}
}
