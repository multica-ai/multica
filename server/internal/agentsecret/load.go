package agentsecret

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/datakey"
)

// EnvWriteMode is "sealed" (default) or "plaintext" for the agent settings
// columns. "plaintext" keeps reading sealed values but writes plaintext; it
// is the rollback target once sealed data exists. The keys themselves are
// configured by the MULTICA_DATA_KEY_* variables (package datakey).
const EnvWriteMode = "MULTICA_AGENT_SECRET_WRITE_MODE"

const (
	WriteModeSealed    = "sealed"
	WriteModePlaintext = "plaintext"
)

// Load builds the codec on top of the shared data keys (datakey.Load). It
// returns (nil, nil) when data key encryption is not configured.
func Load(ctx context.Context, opts datakey.Options) (*Codec, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	writeSealed, err := parseWriteMode(getenv(EnvWriteMode))
	if err != nil {
		return nil, err
	}
	keys, err := datakey.Load(ctx, opts)
	if err != nil || keys == nil {
		return nil, err
	}
	return &Codec{keys: keys, writeSealed: writeSealed}, nil
}

func parseWriteMode(raw string) (bool, error) {
	switch strings.TrimSpace(raw) {
	case "", WriteModeSealed:
		return true, nil
	case WriteModePlaintext:
		return false, nil
	default:
		return false, fmt.Errorf("agentsecret: %s must be %q or %q", EnvWriteMode, WriteModeSealed, WriteModePlaintext)
	}
}
