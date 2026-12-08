package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/kms"

	"github.com/multica-ai/multica/server/internal/datakey"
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
