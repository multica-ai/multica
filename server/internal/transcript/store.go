package transcript

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/storage"
)

// Message mirrors the wire/storage representation of a single task transcript entry.
type Message struct {
	ID              string          `json:"id"`
	TaskID          string          `json:"task_id"`
	Seq             int32           `json:"seq"`
	Type            string          `json:"type"`
	Tool            *string         `json:"tool,omitempty"`
	CallID          *string         `json:"call_id,omitempty"`
	Content         *string         `json:"content,omitempty"`
	Input           json.RawMessage `json:"input,omitempty"`
	Output          *string         `json:"output,omitempty"`
	OutputTruncated bool            `json:"output_truncated,omitempty"`
	CreatedAt       time.Time       `json:"created_at"`
}

// Descriptor caches immutable-for-run metadata about an active task so
// 150ms streaming flushes do not hit PostgreSQL 4 times per batch.
type Descriptor struct {
	TaskID             string
	WorkspaceID        string
	IssueID            string
	ChatSessionID      string
	AgentID            string
	RuntimeID          string
	RuntimeOwnerID     string
	RuntimeVisibility  string
	TranscriptPurged   bool
	ToolDetailsPrivate bool
	ToolDetailsReaders []string
	CachedAt           time.Time
}

type taskBuffer struct {
	mu           sync.Mutex
	messages     []Message
	dirty        bool
	lastFlushed  time.Time
	lastActivity time.Time
}

// Store holds live streaming task transcripts in memory (coalescing consecutive
// streaming text/thinking chunks) and persists compacted gzip-NDJSON blobs to
// object storage on checkpoint/completion — eliminating high-frequency Postgres
// INSERTs, FOR SHARE locks, and unbounded task_message table growth.
type Store struct {
	mu          sync.RWMutex
	buffers     map[string]*taskBuffer
	descriptors map[string]*Descriptor
	// taskStatus tracks live status for running/dispatched tasks to avoid 5s PG polling.
	taskStatus map[string]statusEntry
	// objectKeyCache caches taskID -> transcript_object_key to avoid repeated reads.
	objectKeys map[string]string
}

type statusEntry struct {
	status    string
	expiresAt time.Time
}

func NewStore() *Store {
	return &Store{
		buffers:     make(map[string]*taskBuffer, 256),
		descriptors: make(map[string]*Descriptor, 256),
		taskStatus:  make(map[string]statusEntry, 256),
		objectKeys:  make(map[string]string, 256),
	}
}

// ObjectKey returns the deterministic storage key for a task's compacted transcript.
func ObjectKey(taskID string) string {
	return fmt.Sprintf("transcripts/%s.ndjson.gz", taskID)
}

func (s *Store) GetDescriptor(taskID string, maxAge time.Duration) (*Descriptor, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	d, ok := s.descriptors[taskID]
	s.mu.RUnlock()
	if !ok || time.Since(d.CachedAt) > maxAge {
		return nil, false
	}
	return d, true
}

func (s *Store) SetDescriptor(d *Descriptor) {
	if s == nil || d == nil {
		return
	}
	d.CachedAt = time.Now()
	s.mu.Lock()
	if len(s.descriptors) > 8192 {
		// Evict stale entries
		cutoff := time.Now().Add(-5 * time.Minute)
		for k, v := range s.descriptors {
			if v.CachedAt.Before(cutoff) {
				delete(s.descriptors, k)
			}
		}
	}
	s.descriptors[d.TaskID] = d
	s.mu.Unlock()
}

func (s *Store) InvalidateTask(taskID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	delete(s.descriptors, taskID)
	delete(s.taskStatus, taskID)
	s.mu.Unlock()
}

func (s *Store) GetTaskStatus(taskID string) (string, bool) {
	if s == nil {
		return "", false
	}
	s.mu.RLock()
	e, ok := s.taskStatus[taskID]
	s.mu.RUnlock()
	if !ok || time.Now().After(e.expiresAt) {
		return "", false
	}
	return e.status, true
}

func (s *Store) SetTaskStatus(taskID, status string, ttl time.Duration) {
	if s == nil {
		return
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	s.mu.Lock()
	s.taskStatus[taskID] = statusEntry{status: status, expiresAt: time.Now().Add(ttl)}
	s.mu.Unlock()
}

func (s *Store) getOrCreateBuffer(taskID string) *taskBuffer {
	s.mu.RLock()
	b, ok := s.buffers[taskID]
	s.mu.RUnlock()
	if ok {
		return b
	}
	s.mu.Lock()
	if b, ok = s.buffers[taskID]; !ok {
		b = &taskBuffer{lastActivity: time.Now()}
		s.buffers[taskID] = b
	}
	s.mu.Unlock()
	return b
}

// Append ingests a streaming batch for taskID into the live buffer, coalescing
// adjacent text/thinking fragments into semantic blocks. It returns the
// persisted/broadcast messages (with generated IDs and timestamps).
func (s *Store) Append(taskID string, incoming []Message) []Message {
	if s == nil || len(incoming) == 0 {
		return nil
	}
	b := s.getOrCreateBuffer(taskID)
	now := time.Now().UTC()
	out := make([]Message, 0, len(incoming))

	b.mu.Lock()
	defer b.mu.Unlock()
	b.lastActivity = now
	b.dirty = true

	for _, m := range incoming {
		m.TaskID = taskID
		if m.ID == "" {
			id, err := uuid.NewV7()
			if err == nil {
				m.ID = id.String()
			} else {
				m.ID = uuid.NewString()
			}
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = now
		}

		// Coalesce consecutive streaming text/thinking chunks into the last block
		// if within 16KiB, dramatically shrinking stored block count while keeping
		// every live delta broadcast intact.
		if (m.Type == "text" || m.Type == "thinking") && m.Content != nil && len(b.messages) > 0 {
			last := &b.messages[len(b.messages)-1]
			if last.Type == m.Type && last.Content != nil && len(*last.Content)+len(*m.Content) <= 16384 && m.Seq > last.Seq {
				merged := *last.Content + *m.Content
				last.Content = &merged
				// Still emit the incremental frame to live subscribers with its own seq
				out = append(out, m)
				continue
			}
		}
		// Deduplicate by seq if retried
		if len(b.messages) > 0 && m.Seq <= b.messages[len(b.messages)-1].Seq {
			continue
		}
		b.messages = append(b.messages, m)
		out = append(out, m)
	}
	return out
}

// LiveMessages returns buffered messages for an active task with seq > sinceSeq.
func (s *Store) LiveMessages(taskID string, sinceSeq int32) []Message {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	b, ok := s.buffers[taskID]
	s.mu.RUnlock()
	if !ok {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	res := make([]Message, 0, len(b.messages))
	for _, m := range b.messages {
		if m.Seq > sinceSeq {
			res = append(res, m)
		}
	}
	return res
}

// FlushToStorage serializes the task's buffered messages as gzip-compressed
// NDJSON into object storage. When release is true (task reached terminal state),
// the in-memory buffer is evicted after a successful upload.
func (s *Store) FlushToStorage(ctx context.Context, taskID string, st storage.Storage, release bool) (objectKey string, count int, err error) {
	if s == nil {
		return "", 0, nil
	}
	s.mu.RLock()
	b, ok := s.buffers[taskID]
	s.mu.RUnlock()
	if !ok {
		return "", 0, nil
	}

	b.mu.Lock()
	if len(b.messages) == 0 {
		b.mu.Unlock()
		if release {
			s.evictBuffer(taskID)
		}
		return "", 0, nil
	}
	snapshot := make([]Message, len(b.messages))
	copy(snapshot, b.messages)
	b.dirty = false
	b.lastFlushed = time.Now()
	b.mu.Unlock()

	if st == nil {
		return "", len(snapshot), nil
	}

	var buf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
	if err != nil {
		return "", 0, err
	}
	enc := json.NewEncoder(gz)
	for _, m := range snapshot {
		if err := enc.Encode(m); err != nil {
			_ = gz.Close()
			return "", 0, err
		}
	}
	if err := gz.Close(); err != nil {
		return "", 0, err
	}

	key := ObjectKey(taskID)
	if _, err := st.Upload(ctx, key, buf.Bytes(), "application/x-ndjson+gzip", taskID+".ndjson.gz"); err != nil {
		return "", 0, err
	}
	s.mu.Lock()
	s.objectKeys[taskID] = key
	s.mu.Unlock()
	if release {
		s.evictBuffer(taskID)
	}
	return key, len(snapshot), nil
}

// NeedsCheckpoint reports whether an active task buffer has accumulated enough
// time/data to warrant an async background checkpoint to object storage.
func (s *Store) NeedsCheckpoint(taskID string, interval time.Duration) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	b, ok := s.buffers[taskID]
	s.mu.RUnlock()
	if !ok {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.dirty && time.Since(b.lastFlushed) >= interval
}

func (s *Store) evictBuffer(taskID string) {
	s.mu.Lock()
	delete(s.buffers, taskID)
	delete(s.descriptors, taskID)
	delete(s.taskStatus, taskID)
	s.mu.Unlock()
}

// Purge clears any live buffer and deletes the stored transcript object.
func (s *Store) Purge(ctx context.Context, taskID, objectKey string, st storage.Storage) {
	if s == nil {
		return
	}
	s.evictBuffer(taskID)
	s.mu.Lock()
	delete(s.objectKeys, taskID)
	s.mu.Unlock()
	if st != nil && objectKey != "" {
		st.Delete(ctx, objectKey)
	}
}

// LoadFromStorage streams and decodes a gzip-compressed NDJSON transcript blob.
func LoadFromStorage(ctx context.Context, st storage.Storage, objectKey string, sinceSeq int32) ([]Message, error) {
	if st == nil || objectKey == "" {
		return nil, nil
	}
	rc, err := st.GetReader(ctx, objectKey)
	if err != nil {
		return nil, err
	}
	defer rc.Close()

	gz, err := gzip.NewReader(rc)
	if err != nil {
		return nil, err
	}
	defer gz.Close()

	var msgs []Message
	scanner := bufio.NewScanner(gz)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var m Message
		if err := json.Unmarshal(line, &m); err != nil {
			continue
		}
		if m.Seq > sinceSeq {
			msgs = append(msgs, m)
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return msgs, err
	}
	return msgs, nil
}
