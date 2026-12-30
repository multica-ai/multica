package service

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/kms"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/datakey"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type overlayKeyStore struct {
	rows []db.ListDataEncryptionKeysRow
}

func (s *overlayKeyStore) ListDataEncryptionKeys(context.Context) ([]db.ListDataEncryptionKeysRow, error) {
	return s.rows, nil
}

type overlayRefusingKMS struct{}

func (overlayRefusingKMS) Decrypt(context.Context, *kms.DecryptInput, ...func(*kms.Options)) (*kms.DecryptOutput, error) {
	return nil, errors.New("AccessDeniedException")
}

// An overlay that was built but cannot be sealed (keys exist, none loaded in
// this process) fails the build instead of being dropped, so no task is
// enqueued without the apps its originator connected.
func TestBuildRuntimeMCPOverlayFailsWhenItCannotBeSealed(t *testing.T) {
	ctx := context.Background()
	store := &overlayKeyStore{}
	codec, err := agentsecret.Load(ctx, datakey.Options{
		Getenv: func(k string) string {
			if k == datakey.EnvKMSKeyID {
				return "arn:aws:kms:us-east-1:111122223333:key/test"
			}
			return ""
		},
		Store:  store,
		NewKMS: func(context.Context) (datakey.KMSDecrypter, error) { return overlayRefusingKMS{}, nil },
	})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	store.rows = []db.ListDataEncryptionKeysRow{{ID: 1, WrappedKey: []byte("w")}}
	if err := codec.Reload(ctx); err != nil {
		t.Fatal(err)
	}

	builder := &stubOverlayBuilder{resp: json.RawMessage(`{"mcpServers":{"composio":{"type":"http","url":"https://mcp.example/session"}}}`)}
	svc := &TaskService{Composio: builder, FeatureFlags: composioMCPAppsTestFlags(true), AgentSecrets: codec}
	agent := db.Agent{
		ID:          pgtype.UUID{Bytes: [16]byte{2}, Valid: true},
		WorkspaceID: pgtype.UUID{Bytes: [16]byte{3}, Valid: true},
	}
	got, err := svc.buildRuntimeMCPOverlay(ctx, pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, agent)
	if !errors.Is(err, agentsecret.ErrKeyUnavailable) || !agentsecret.Retryable(err) {
		t.Fatalf("err = %v, want retryable ErrKeyUnavailable", err)
	}
	if len(got.Overlay) != 0 {
		t.Fatalf("overlay = %s; want none", got.Overlay)
	}

	// A Composio failure stays soft: no overlay, no error.
	builder.err = errors.New("composio down")
	if got, err := svc.buildRuntimeMCPOverlay(ctx, pgtype.UUID{Bytes: [16]byte{1}, Valid: true}, agent); err != nil || len(got.Overlay) != 0 {
		t.Fatalf("composio failure: %+v, %v; want empty, nil", got, err)
	}
}
