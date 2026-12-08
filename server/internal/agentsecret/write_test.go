package agentsecret

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/kms"

	"github.com/multica-ai/multica/server/internal/datakey"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type stubStore struct {
	rows []db.ListDataEncryptionKeysRow
}

func (s *stubStore) ListDataEncryptionKeys(context.Context) ([]db.ListDataEncryptionKeysRow, error) {
	return s.rows, nil
}

// kmsRefusing unwraps every key except the listed ids, into a key filled
// with its id.
type kmsRefusing map[string]bool

func (m kmsRefusing) Decrypt(_ context.Context, in *kms.DecryptInput, _ ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	id := in.EncryptionContext[datakey.EncryptionContextKeyID]
	if m[id] {
		return nil, errors.New("AccessDeniedException")
	}
	n, _ := strconv.Atoi(id)
	return &kms.DecryptOutput{Plaintext: bytes.Repeat([]byte{byte(n)}, 32)}, nil
}

type refusingKMS struct{}

func (refusingKMS) Decrypt(context.Context, *kms.DecryptInput, ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	return nil, errors.New("AccessDeniedException")
}

// The key table holds a key, but none unwraps in this process: writes fail
// retryably instead of storing plaintext next to sealed values. An empty
// table, and plaintext write mode, still write plaintext.
func TestWriteRefusesPlaintextOnceKeysExistButNoneLoads(t *testing.T) {
	ws := testWorkspace(1)
	for _, mode := range []string{"", WriteModePlaintext} {
		store := &stubStore{}
		c, err := Load(context.Background(), datakey.Options{
			Getenv: func(k string) string {
				switch k {
				case datakey.EnvKMSKeyID:
					return "arn:aws:kms:us-east-1:111122223333:key/test"
				case EnvWriteMode:
					return mode
				}
				return ""
			},
			Store:  store,
			NewKMS: func(context.Context) (datakey.KMSDecrypter, error) { return refusingKMS{}, nil },
		})
		if err != nil || c == nil {
			t.Fatalf("Load with an empty table: %v, %v", c, err)
		}
		value := []byte(`{"K":"v"}`)
		if plain, sealed, err := c.Write(FieldAgentCustomEnv, ws, value, []byte(`{}`)); err != nil || sealed != nil || string(plain) != string(value) {
			t.Fatalf("mode %q, empty table: Write = %q, %v, %v; want plaintext", mode, plain, sealed, err)
		}

		store.rows = []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("w")}}
		if err := c.keys.Reload(context.Background()); err != nil {
			t.Fatal(err)
		}
		plain, sealed, err := c.Write(FieldAgentCustomEnv, ws, value, []byte(`{}`))
		if mode == WriteModePlaintext {
			if err != nil || string(plain) != string(value) || sealed != nil {
				t.Fatalf("plaintext mode: Write = %q, %v, %v; want plaintext", plain, sealed, err)
			}
			continue
		}
		if !errors.Is(err, ErrKeyUnavailable) || !Retryable(err) {
			t.Fatalf("Write with no usable key: err = %v, want retryable ErrKeyUnavailable", err)
		}
		if _, err := c.SealJSON(FieldTaskRuntimeMcpOverlay, ws, value); !errors.Is(err, ErrKeyUnavailable) {
			t.Fatalf("SealJSON with no usable key: err = %v, want ErrKeyUnavailable", err)
		}
		if plain, sealed, err := c.Write(FieldAgentCustomEnv, ws, []byte(`{}`), []byte(`{}`)); err != nil || sealed != nil || string(plain) != `{}` {
			t.Fatalf("empty map with no usable key: Write = %q, %v, %v; want the placeholder", plain, sealed, err)
		}
	}
}

// encrypt and reencrypt never rewrite values under an older key: when this
// process could not load the newest key in the table (during an emergency
// rotation, the replacement), they stop before the first write.
func TestBackfillRefusesWhenTheNewestKeyIsNotLoaded(t *testing.T) {
	store := &stubStore{rows: []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("w")}, {ID: 2, WrappedKey: []byte("w")}}}
	c, err := Load(context.Background(), datakey.Options{
		Getenv: func(k string) string {
			if k == datakey.EnvKMSKeyID {
				return "arn:aws:kms:us-east-1:111122223333:key/test"
			}
			return ""
		},
		Store:  store,
		NewKMS: func(context.Context) (datakey.KMSDecrypter, error) { return kmsRefusing{"2": true}, nil },
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.LatestKeyID() != 1 {
		t.Fatalf("latest = %d, want 1", c.LatestKeyID())
	}
	for _, dir := range []Direction{Encrypt, Reencrypt} {
		// A nil query set proves the check runs before any database access.
		if _, err := Backfill(context.Background(), nil, c, dir, 10); !errors.Is(err, ErrKeyUnavailable) {
			t.Fatalf("direction %d: err = %v, want ErrKeyUnavailable", dir, err)
		}
	}
}
