package secretrekey

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

func TestWebhookChannelCredentialsRotateWithAdditionalData(t *testing.T) {
	f := setupRekey(t)
	ctx := context.Background()
	for _, tc := range []struct{ name, field string }{
		{"max", "credentials_encrypted"}, {"express", "bot_secret_encrypted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			targets, envs, err := Select([]string{tc.name})
			if err != nil {
				t.Fatal(err)
			}
			if len(targets) != 1 || len(envs) != 1 {
				t.Fatal("expected one credential target and one key")
			}
			botID := uuid.NewString()
			serverURL := "https://cts.example.test"
			aad := []byte(botID)
			if tc.name == "express" {
				aad = []byte("express\x00" + botID + "\x00" + serverURL)
			}
			sealed, err := f.oldBox.SealWithAAD([]byte("synthetic-credential"), aad)
			if err != nil {
				t.Fatal(err)
			}
			cfg, err := json.Marshal(map[string]string{"app_id": botID, "server_url": serverURL, tc.field: base64.StdEncoding.EncodeToString(sealed)})
			if err != nil {
				t.Fatal(err)
			}
			var id string
			if err := f.pool.QueryRow(ctx, `INSERT INTO channel_installation (workspace_id, agent_id, channel_type, installer_user_id, config) VALUES ($1, gen_random_uuid(), $2, gen_random_uuid(), $3::jsonb) RETURNING id::text`, f.workspace, tc.name, cfg).Scan(&id); err != nil {
				t.Fatal(err)
			}
			boxes := map[string]*secretbox.Box{envs[0]: f.newBox}
			reports, err := Run(ctx, f.pool, targets, boxes, true)
			if err != nil {
				t.Fatal(err)
			}
			if len(reports) != 1 || reports[0].Unreadable != 0 {
				t.Fatalf("rotation failed: %+v", reports)
			}
			var stored string
			if err := f.pool.QueryRow(ctx, `SELECT config ->> $2 FROM channel_installation WHERE id=$1`, id, tc.field).Scan(&stored); err != nil {
				t.Fatal(err)
			}
			ciphertext, err := base64.StdEncoding.DecodeString(stored)
			if err != nil {
				t.Fatal(err)
			}
			plain, err := f.newOnly.OpenWithAAD(ciphertext, aad)
			if err != nil || string(plain) != "synthetic-credential" {
				t.Fatalf("new key cannot open rotated credentials: %v", err)
			}
			if _, err := f.oldBox.OpenWithAAD(ciphertext, aad); err == nil {
				t.Fatal("previous key still opens rotated credential")
			}
			reports, err = Run(ctx, f.pool, targets, boxes, true)
			if err != nil || reports[0].Current != 1 {
				t.Fatalf("repeat rotation not idempotent: %+v %v", reports, err)
			}
		})
	}
}
