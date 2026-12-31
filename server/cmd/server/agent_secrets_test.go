package main

import (
	"bytes"
	"context"
	"errors"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/datakey"
	"github.com/multica-ai/multica/server/internal/dbstartup"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type fakeAgentSecretState struct {
	keys   []db.ListDataEncryptionKeysRow
	sealed bool
	err    error
}

func (f *fakeAgentSecretState) ListDataEncryptionKeys(context.Context) ([]db.ListDataEncryptionKeysRow, error) {
	return f.keys, f.err
}

func (f *fakeAgentSecretState) HasSealedAgentSecrets(context.Context) (bool, error) {
	return f.sealed, f.err
}

func (f *fakeAgentSecretState) CountDataEncryptionKeys(context.Context) (int64, error) {
	return int64(len(f.keys)), f.err
}

type stubKMS struct{}

func (stubKMS) Decrypt(context.Context, *kms.DecryptInput, ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	return &kms.DecryptOutput{Plaintext: bytes.Repeat([]byte{7}, 32)}, nil
}

func agentSecretOptions(env map[string]string, state *fakeAgentSecretState) datakey.Options {
	return datakey.Options{
		Getenv: func(k string) string { return env[k] },
		Store:  state,
		NewKMS: func(context.Context) (datakey.KMSDecrypter, error) { return stubKMS{}, nil },
	}
}

var kmsEnv = map[string]string{
	datakey.EnvKMSKeyID: "arn:aws:kms:us-east-1:111122223333:key/test",
}

func TestLoadAgentSecretsNotConfigured(t *testing.T) {
	ctx := context.Background()
	state := &fakeAgentSecretState{}
	if codec, err := loadAgentSecretsWith(ctx, agentSecretOptions(nil, state), state); codec != nil || err != nil {
		t.Fatalf("nothing stored: %v, %v; want plaintext mode", codec, err)
	}

	state = &fakeAgentSecretState{sealed: true}
	if _, err := loadAgentSecretsWith(ctx, agentSecretOptions(nil, state), state); err == nil ||
		!strings.Contains(err.Error(), datakey.EnvKMSKeyID) {
		t.Fatalf("sealed data without configuration: err = %v; want refusal", err)
	}

	state = &fakeAgentSecretState{keys: []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("w")}}}
	if _, err := loadAgentSecretsWith(ctx, agentSecretOptions(nil, state), state); err == nil {
		t.Fatal("keys in the table without configuration must refuse to start")
	}

	state = &fakeAgentSecretState{err: errors.New("db down")}
	if _, err := loadAgentSecretsWith(ctx, agentSecretOptions(nil, state), state); err == nil {
		t.Fatal("a failed check must not fall back to plaintext")
	}
}

func TestLoadAgentSecretsConfigured(t *testing.T) {
	ctx := context.Background()
	state := &fakeAgentSecretState{keys: []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("w")}}}
	codec, err := loadAgentSecretsWith(ctx, agentSecretOptions(kmsEnv, state), state)
	if err != nil || codec == nil || !codec.WritesSealed() || codec.LatestKeyID() != 1 {
		t.Fatalf("key in the table: %v, %v", codec, err)
	}

	state = &fakeAgentSecretState{}
	codec, err = loadAgentSecretsWith(ctx, agentSecretOptions(kmsEnv, state), state)
	if err != nil || codec == nil || codec.WritesSealed() {
		t.Fatalf("empty key table: %v, %v; want a codec that writes plaintext", codec, err)
	}

	state = &fakeAgentSecretState{sealed: true}
	if _, err := loadAgentSecretsWith(ctx, agentSecretOptions(kmsEnv, state), state); err == nil {
		t.Fatal("sealed data with an empty key table must refuse to start")
	}
}

// A value sealed with a key this process has not loaded yet must open while
// transactions hold every connection of the request pool.
func TestDataKeyReloadDoesNotNeedTheRequestPool(t *testing.T) {
	ctx := t.Context()
	// The real key table is append-only and shared, so use one in a schema of
	// its own.
	schema := "data_key_pool_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := testPool.Exec(ctx, `CREATE SCHEMA `+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), `DROP SCHEMA `+schema+` CASCADE`); err != nil {
			t.Errorf("drop schema: %v", err)
		}
	})
	keyTable := schema + ".data_encryption_key"
	if _, err := testPool.Exec(ctx, `CREATE TABLE `+keyTable+` (id INTEGER PRIMARY KEY, wrapped_key BYTEA NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	addKey := func(id int) {
		t.Helper()
		if _, err := testPool.Exec(ctx, `INSERT INTO `+keyTable+` (id, wrapped_key) VALUES ($1, 'w')`, id); err != nil {
			t.Fatal(err)
		}
	}
	addKey(1)

	dsn, err := url.Parse(testPool.Config().ConnString())
	if err != nil {
		t.Fatal(err)
	}
	q := dsn.Query()
	q.Set("search_path", schema+",public")
	// Sizing for the request pool must not grow the key pool.
	q.Set("pool_max_conns", "2")
	q.Set("pool_min_conns", "2")
	q.Set("pool_min_idle_conns", "2")
	dsn.RawQuery = q.Encode()

	t.Setenv(primaryPoolSizing.maxConnsEnv, "")
	t.Setenv(primaryPoolSizing.minConnsEnv, "")
	requestPool, err := newDBPool(ctx, dsn.String(), dbstartup.DefaultConnectTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(requestPool.Close)
	keyPool, err := newDataKeyDBPool(ctx, dsn.String(), dbstartup.DefaultConnectTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(keyPool.Close)
	if cfg := keyPool.Config(); cfg.MaxConns != 1 || cfg.MinConns != 0 || cfg.MinIdleConns != 0 {
		t.Fatalf("key pool max=%d min=%d min idle=%d, want 1, 0, 0", cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns)
	}

	opts := agentSecretOptions(kmsEnv, nil)
	opts.Store = db.New(keyPool)
	codec, err := loadAgentSecretsWith(ctx, opts, queriesAgentSecretState{db.New(requestPool)})
	if err != nil || codec.LatestKeyID() != 1 {
		t.Fatalf("load codec: %v, latest key %d", err, codec.LatestKeyID())
	}

	// Another replica rotates to key 2 and seals a value with it.
	addKey(2)
	rotated, err := agentsecret.NewStaticCodec(map[uint32][]byte{2: bytes.Repeat([]byte{7}, 32)}, true)
	if err != nil {
		t.Fatal(err)
	}
	workspaceID := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	sealed, err := rotated.Seal(agentsecret.FieldAgentCustomEnv, workspaceID, []byte(`{"COLOR":"green"}`))
	if err != nil {
		t.Fatal(err)
	}

	for range requestPool.Config().MaxConns {
		tx, err := requestPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback(context.Background())
	}
	plain, err := codec.Open(agentsecret.FieldAgentCustomEnv, workspaceID, sealed)
	if err != nil || string(plain) != `{"COLOR":"green"}` {
		t.Fatalf("open under the new key: %q, %v", plain, err)
	}
}

type atomicKeyCounter struct{ n atomic.Int64 }

func (c *atomicKeyCounter) CountDataEncryptionKeys(context.Context) (int64, error) {
	return c.n.Load(), nil
}

func TestWatchForDataKeysShutsDownOnceAKeyAppears(t *testing.T) {
	counter := &atomicKeyCounter{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	stopped := make(chan struct{})
	done := make(chan struct{})
	go func() {
		watchForDataKeys(ctx, counter, 5*time.Millisecond, func() { close(stopped) })
		close(done)
	}()
	select {
	case <-stopped:
		t.Fatal("shut down while the key table is empty")
	case <-time.After(30 * time.Millisecond):
	}
	counter.n.Store(1)
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("did not shut down after a key appeared")
	}
	<-done
}
