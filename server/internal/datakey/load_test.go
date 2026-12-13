package datakey

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/kms"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const testKMSKeyARN = "arn:aws:kms:us-east-1:111122223333:key/test"

// fakeKMS unwraps "wrapped-<id>" blobs into testKey(id) when called with the
// pinned key and the encryption context for that id.
type fakeKMS struct {
	mu    sync.Mutex
	calls int
	fail  map[string]bool // key id -> fail
}

func (f *fakeKMS) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	id := in.EncryptionContext[EncryptionContextKeyID]
	if aws.ToString(in.KeyId) != testKMSKeyARN ||
		in.EncryptionContext[EncryptionContextPurpose] != PurposeDataKey ||
		string(in.CiphertextBlob) != "wrapped-"+id || f.fail[id] {
		return nil, errors.New("InvalidCiphertextException")
	}
	n, _ := strconv.Atoi(id)
	return &kms.DecryptOutput{Plaintext: testKey(byte(n))}, nil
}

func (f *fakeKMS) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeStore struct {
	mu    sync.Mutex
	rows  []db.ListDataEncryptionKeysRow
	err   error
	reads int
	delay time.Duration
}

func (s *fakeStore) ListDataEncryptionKeys(context.Context) ([]db.ListDataEncryptionKeysRow, error) {
	time.Sleep(s.delay)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	return append([]db.ListDataEncryptionKeysRow(nil), s.rows...), s.err
}

func (s *fakeStore) add(id int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows = append(s.rows, db.ListDataEncryptionKeysRow{ID: id, WrappedKey: []byte("wrapped-" + strconv.Itoa(int(id)))})
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

var kmsEnv = map[string]string{EnvKMSKeyID: testKMSKeyARN}

func testKey(fill byte) []byte { return bytes.Repeat([]byte{fill}, 32) }

func mustKeyring(t *testing.T, keys map[uint32][]byte) *Keyring {
	t.Helper()
	k, err := NewStaticKeyring(keys)
	if err != nil {
		t.Fatalf("NewStaticKeyring: %v", err)
	}
	return k
}

var testContext = []byte("table.column\x00owner")

func loadWith(t *testing.T, store *fakeStore, k *fakeKMS) (*Keyring, error) {
	t.Helper()
	return Load(context.Background(), Options{
		Getenv: envOf(kmsEnv),
		Store:  store,
		NewKMS: func(context.Context) (KMSDecrypter, error) { return k, nil },
	})
}

func TestParseConfig(t *testing.T) {
	if cfg, err := ParseConfig(envOf(nil)); cfg != nil || err != nil {
		t.Fatalf("nothing configured: %v, %v; want nil, nil", cfg, err)
	}
	cfg, err := ParseConfig(envOf(kmsEnv))
	if err != nil || cfg.KMSKeyID != testKMSKeyARN || cfg.ReloadInterval != time.Hour {
		t.Fatalf("defaults: %+v, %v", cfg, err)
	}
	bad := []map[string]string{
		{EnvKMSKeyID: testKMSKeyARN, EnvReloadInterval: "5s"},
		{EnvKMSKeyID: testKMSKeyARN, EnvReloadInterval: "hourly"},
	}
	for _, env := range bad {
		if _, err := ParseConfig(envOf(env)); err == nil {
			t.Errorf("ParseConfig(%v) succeeded", env)
		}
	}
}

func TestLoadUnwrapsEveryKeyAndSealsWithTheNewest(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{}
	store.add(1)
	store.add(2)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.KeyCount() != 2 || c.LatestKeyID() != 2 || !c.HasKey() {
		t.Fatalf("keys=%d latest=%d hasKey=%v", c.KeyCount(), c.LatestKeyID(), c.HasKey())
	}
	sealed, err := c.Seal(testContext, []byte(`{"K":"v"}`))
	if err != nil {
		t.Fatal(err)
	}
	// Opening with a keyring that only holds key 2 proves which key sealed it.
	only2 := mustKeyring(t, map[uint32][]byte{2: testKey(2)})
	if _, err := only2.Open(testContext, sealed); err != nil {
		t.Fatalf("value was not sealed with key 2: %v", err)
	}
}

func TestLoadEmptyTableHasNoKey(t *testing.T) {
	c, err := loadWith(t, &fakeStore{}, &fakeKMS{})
	if err != nil || c == nil {
		t.Fatalf("Load: %v, %v", c, err)
	}
	if c.HasKey() {
		t.Fatal("an empty key table must not produce a sealing key")
	}
	if _, err := c.Seal(testContext, []byte("v")); !errors.Is(err, ErrNoKey) {
		t.Fatalf("Seal err = %v, want ErrNoKey", err)
	}
}

func TestLoadRefusesKeysThatDoNotUnwrap(t *testing.T) {
	store := &fakeStore{}
	store.add(1)
	_, err := loadWith(t, store, &fakeKMS{fail: map[string]bool{"1": true}})
	if err == nil {
		t.Fatal("Load succeeded with a key KMS refused to unwrap")
	}
	if strings.Contains(err.Error(), "wrapped-1") {
		t.Fatalf("error leaks the wrapped key: %v", err)
	}

	store = &fakeStore{err: errors.New("db down")}
	if _, err := loadWith(t, store, &fakeKMS{}); err == nil {
		t.Fatal("Load succeeded without reading the key table")
	}
}

func TestReloadAddsNewKeysAndSkipsBrokenOnes(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{fail: map[string]bool{"2": true}}
	store.add(1)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	store.add(2) // KMS refuses this one
	if err := c.Reload(context.Background()); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if c.LatestKeyID() != 1 {
		t.Fatalf("latest = %d; a key that does not unwrap must not become the sealing key", c.LatestKeyID())
	}
	// Writes keep going with the newest key that did load.
	if sealed, err := c.Seal(testContext, []byte("v")); err != nil {
		t.Fatalf("Seal while a newer key is not loaded: %v", err)
	} else if id, _ := KeyIDOf(sealed); id != 1 {
		t.Fatalf("sealed with key %d, want 1", id)
	}
	sealedWith2, err := mustKeyring(t, map[uint32][]byte{2: testKey(2)}).Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	c.loader.lastMissReload = time.Time{}
	if _, err := c.Open(testContext, sealedWith2); !errors.Is(err, ErrKeyUnavailable) {
		t.Fatalf("Open under a key KMS refused: err = %v, want ErrKeyUnavailable (retryable)", err)
	}
	store.add(3)
	before := k.callCount()
	if err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.LatestKeyID() != 3 || c.KeyCount() != 2 {
		t.Fatalf("latest=%d keys=%d; want 3 and 2", c.LatestKeyID(), c.KeyCount())
	}
	// Key 1 stays in memory: only the broken key 2 and the new key 3 hit KMS.
	if got := k.callCount() - before; got != 2 {
		t.Fatalf("reload made %d KMS calls, want 2", got)
	}
}

func TestOpenReloadsOnUnknownKeyID(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{}
	store.add(1)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	// Another replica already sealed a value with key 2.
	store.add(2)
	sealed, err := mustKeyring(t, map[uint32][]byte{2: testKey(2)}).Seal(testContext, []byte(`{"K":"v"}`))
	if err != nil {
		t.Fatal(err)
	}
	c.loader.lastMissReload = time.Time{}
	got, err := c.Open(testContext, sealed)
	if err != nil || string(got) != `{"K":"v"}` {
		t.Fatalf("Open after reload = %q, %v", got, err)
	}
	if c.LatestKeyID() != 2 {
		t.Fatalf("latest = %d after reload, want 2", c.LatestKeyID())
	}

	// A burst of reads naming a key newer than any in the table reloads at
	// most once, and reports it as not loaded yet (retryable).
	bogus := append([]byte(nil), sealed...)
	bogus[4] = 9
	c.loader.lastMissReload = time.Time{}
	store.mu.Lock()
	readsBefore := store.reads
	store.mu.Unlock()
	for range 5 {
		if _, err := c.Open(testContext, bogus); !errors.Is(err, ErrKeyUnavailable) {
			t.Fatalf("Open(future key) err = %v, want ErrKeyUnavailable", err)
		}
	}
	store.mu.Lock()
	reads := store.reads - readsBefore
	store.mu.Unlock()
	if reads != 1 {
		t.Fatalf("5 reads of an unknown key id reloaded the key table %d times, want 1", reads)
	}
}

// Hundreds of concurrent reads that all hit a key id this process has not
// loaded yet must cost one key table read and one KMS call, not one each.
func TestConcurrentMissesReloadOnce(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{}
	store.add(1)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	store.add(2)
	sealed, err := mustKeyring(t, map[uint32][]byte{2: testKey(2)}).Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	c.loader.mu.Lock()
	c.loader.lastMissReload = time.Time{}
	c.loader.mu.Unlock()
	store.mu.Lock()
	store.delay = 20 * time.Millisecond
	readsBefore := store.reads
	store.mu.Unlock()
	kmsBefore := k.callCount()

	const readers = 300
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make(chan error, readers)
	for range readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if got, err := c.Open(testContext, sealed); err != nil || string(got) != "v" {
				errs <- fmt.Errorf("Open = %q, %v", got, err)
			}
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	store.mu.Lock()
	reads := store.reads - readsBefore
	store.mu.Unlock()
	if reads != 1 {
		t.Errorf("%d concurrent misses read the key table %d times, want 1", readers, reads)
	}
	if calls := k.callCount() - kmsBefore; calls != 1 {
		t.Errorf("%d concurrent misses made %d KMS calls, want 1", readers, calls)
	}
}

// The key table is append-only. A loaded key whose row goes missing stays in
// memory, so values sealed with it keep opening.
func TestReloadKeepsKeysWhoseRowDisappeared(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{}
	store.add(1)
	store.add(2)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	old, err := mustKeyring(t, map[uint32][]byte{1: testKey(1)}).Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	store.mu.Lock()
	store.rows = store.rows[1:] // row 1 missing
	store.mu.Unlock()
	if err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Open(testContext, old); err != nil || string(got) != "v" {
		t.Fatalf("Open under key 1 after its row went missing = %q, %v", got, err)
	}
}

// A key id that was never in the table, although newer ids are, cannot appear
// in a value this deployment sealed: the error is permanent.
func TestOpenUnderUnlistedOlderKeyIsPermanent(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{}
	store.add(1)
	store.add(3)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := mustKeyring(t, map[uint32][]byte{2: testKey(2)}).Seal(testContext, []byte("v"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Open(testContext, sealed); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("Open under unlisted key 2: err = %v, want ErrUnknownKey", err)
	}
}

// A failed poll is retried within a minute instead of waiting a full interval.
func TestRunRetriesFailedPollSoon(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{fail: map[string]bool{"2": true}}
	store.add(1)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	c.loader.interval = time.Hour
	c.loader.retry = 20 * time.Millisecond
	// The first poll happens after the full interval; shorten only that.
	store.add(2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// Mark key 2 as seen but not loaded, as a poll that hit a KMS error would.
	if err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if c.LatestKeyID() != 1 {
		t.Fatalf("latest=%d, want 1", c.LatestKeyID())
	}
	c.loader.interval = 20 * time.Millisecond // first tick soon
	k.mu.Lock()
	k.fail = nil // KMS recovers
	k.mu.Unlock()
	go c.Run(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for c.LatestKeyID() != 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if c.LatestKeyID() != 2 {
		t.Fatal("the poll did not pick up the recovered key")
	}
}

func TestNextPollRetriesSoonUntilEveryKeyIsLoaded(t *testing.T) {
	store, k := &fakeStore{}, &fakeKMS{fail: map[string]bool{"2": true}}
	store.add(1)
	c, err := loadWith(t, store, k)
	if err != nil {
		t.Fatal(err)
	}
	l := c.loader
	if got := l.nextPoll(c, nil); got != time.Hour {
		t.Fatalf("healthy: next poll in %v, want 1h", got)
	}
	if got := l.nextPoll(c, errors.New("db down")); got != time.Minute {
		t.Fatalf("failed read: next poll in %v, want 1m", got)
	}
	store.add(2)
	if err := c.Reload(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := l.nextPoll(c, nil); got != time.Minute {
		t.Fatalf("key 2 not loaded: next poll in %v, want 1m", got)
	}
}

// One row that does not unwrap does not block startup while another does:
// the table is append-only, so a bad row would otherwise block every start.
func TestLoadSkipsABadRowWhenAnotherKeyUnwraps(t *testing.T) {
	store := &fakeStore{}
	store.add(1)
	store.add(2)
	c, err := loadWith(t, store, &fakeKMS{fail: map[string]bool{"2": true}})
	if err != nil {
		t.Fatalf("Load with one bad row: %v", err)
	}
	if c.LatestKeyID() != 1 || c.KeyCount() != 1 || !c.InUse() {
		t.Fatalf("latest=%d keys=%d inUse=%v; want 1, 1, true", c.LatestKeyID(), c.KeyCount(), c.InUse())
	}
}
