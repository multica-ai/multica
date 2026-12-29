package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/datakey"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// agentSecretState answers the startup checks against the database.
type agentSecretState interface {
	datakey.KeyStore
	HasSealedAgentSecrets(ctx context.Context) (bool, error)
	CountDataEncryptionKeys(ctx context.Context) (int64, error)
}

type queriesAgentSecretState struct{ *db.Queries }

func (s queriesAgentSecretState) HasSealedAgentSecrets(ctx context.Context) (bool, error) {
	present, err := s.Queries.HasSealedAgentSecrets(ctx)
	if err != nil {
		return false, err
	}
	return present.Valid && present.Bool, nil
}

// loadAgentSecrets loads the data keys for agent settings from the key table.
// Without encryption configured it allows plaintext storage, unless the
// database already holds keys or sealed values: starting without them would
// leave those agents unable to run, so that is a configuration error rather
// than a degraded mode.
//
// keys reads the key table for the codec's whole lifetime. It must not share
// the request pool (see newDataKeyDBPool).
func loadAgentSecrets(ctx context.Context, queries *db.Queries, keys datakey.KeyStore) (*agentsecret.Codec, error) {
	return loadAgentSecretsWith(ctx, datakey.Options{Store: keys}, queriesAgentSecretState{queries})
}

func loadAgentSecretsWith(ctx context.Context, opts datakey.Options, state agentSecretState) (*agentsecret.Codec, error) {
	codec, err := agentsecret.Load(ctx, opts)
	if err != nil {
		return nil, err
	}
	if codec != nil {
		if !codec.HasKey() {
			sealed, err := state.HasSealedAgentSecrets(ctx)
			if err != nil {
				return nil, fmt.Errorf("check stored agent settings: %w", err)
			}
			if sealed {
				return nil, errors.New("the database holds encrypted agent settings but the data_encryption_key table has no usable key")
			}
			slog.Warn("agent secret encryption is configured but the data_encryption_key table is empty: agent settings are stored unencrypted until a key is added")
		}
		writeMode := agentsecret.WriteModeSealed
		if !codec.WritesSealed() {
			writeMode = agentsecret.WriteModePlaintext
		}
		slog.Info("agent secret encryption enabled",
			"keys", codec.KeyCount(), "latest_key_id", codec.LatestKeyID(), "write_mode", writeMode)
		return codec, nil
	}
	keys, err := state.CountDataEncryptionKeys(ctx)
	if err != nil {
		return nil, fmt.Errorf("check agent secret keys: %w", err)
	}
	sealed, err := state.HasSealedAgentSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("check stored agent settings: %w", err)
	}
	if keys > 0 || sealed {
		return nil, errors.New("the database holds agent secret keys or encrypted agent settings but " +
			datakey.EnvKMSKeyID + " is not set")
	}
	slog.Warn("agent secret encryption is not configured: agent env, args and MCP config are stored unencrypted")
	return nil, nil
}

// dataKeyWatchInterval is how often a replica without the KMS configuration
// checks whether the data key table has received a key.
const dataKeyWatchInterval = 5 * time.Minute

type dataKeyCounter interface {
	CountDataEncryptionKeys(ctx context.Context) (int64, error)
}

// watchForDataKeys runs on a replica that started without the KMS
// configuration while the data key table was empty. Once the key service adds
// a key, that replica would keep writing plaintext and could not read values
// sealed by configured replicas, so it calls shutdown; the restart then fails
// the startup check until the configuration is fixed, which surfaces as a
// crash loop instead of silent plaintext writes.
func watchForDataKeys(ctx context.Context, counter dataKeyCounter, interval time.Duration, shutdown func()) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			n, err := counter.CountDataEncryptionKeys(ctx)
			if err != nil {
				slog.Warn("data key watch: count keys failed", "error", err)
				continue
			}
			if n > 0 {
				slog.Error("the data key table now holds keys but " + datakey.EnvKMSKeyID +
					" is not set: shutting down so this replica cannot keep writing plaintext")
				shutdown()
				return
			}
		}
	}
}
