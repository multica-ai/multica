package datakey

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/kms"

	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Environment variables, read once at startup.
const (
	// EnvKMSKeyID enables encryption and pins the KMS key ARN every wrapped
	// data key in the data_encryption_key table must decrypt under. A row
	// wrapped by any other KMS key is rejected. Unset: encryption is off.
	EnvKMSKeyID = "MULTICA_DATA_KEY_KMS_KEY_ID"
	// EnvReloadInterval is how often the key table is polled (Go duration).
	// Default 1h.
	EnvReloadInterval = "MULTICA_DATA_KEY_RELOAD_INTERVAL"
)

const (
	defaultReloadInterval = time.Hour
	// missReloadInterval rate-limits the reloads triggered by an unknown key
	// id, so a burst of reads (or a corrupt value) cannot flood the database
	// and KMS.
	missReloadInterval = 10 * time.Second
	// retryInterval replaces the poll interval after a failed poll, so a
	// process that missed a new key catches up within minutes.
	retryInterval = time.Minute
	reloadTimeout = 30 * time.Second
)

// Encryption context keys bound to every wrapped data key. The KMS key policy
// should require EncryptionContextPurpose.
const (
	EncryptionContextPurpose = "multica:purpose"
	EncryptionContextKeyID   = "multica:key_id"
	PurposeDataKey           = "data-encryption-key"
)

// KMSEncryptionContext returns the encryption context a data key with id is
// wrapped under. The key service must use the same context.
func KMSEncryptionContext(id uint32) map[string]string {
	return map[string]string{
		EncryptionContextPurpose: PurposeDataKey,
		EncryptionContextKeyID:   strconv.FormatUint(uint64(id), 10),
	}
}

// KMSDecrypter is the subset of the KMS client the loader uses.
type KMSDecrypter interface {
	Decrypt(ctx context.Context, params *kms.DecryptInput, optFns ...func(*kms.Options)) (*kms.DecryptOutput, error)
}

// KeyStore reads the key table. *db.Queries implements it.
type KeyStore interface {
	ListDataEncryptionKeys(ctx context.Context) ([]db.ListDataEncryptionKeysRow, error)
}

// Options carries the loader's dependencies. Zero values use the process
// environment and the default AWS credential chain.
type Options struct {
	Getenv func(string) string
	// Store reads the key table. Required when encryption is configured.
	Store KeyStore
	// NewKMS builds the KMS client. Defaults to the default AWS config chain
	// (IRSA / Pod Identity in EKS).
	NewKMS func(ctx context.Context) (KMSDecrypter, error)
}

// Config is the parsed data key configuration.
type Config struct {
	KMSKeyID       string
	ReloadInterval time.Duration
}

// ParseConfig reads the data key configuration. It returns (nil, nil) when
// encryption is not configured.
func ParseConfig(getenv func(string) string) (*Config, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := &Config{KMSKeyID: strings.TrimSpace(getenv(EnvKMSKeyID)), ReloadInterval: defaultReloadInterval}
	if cfg.KMSKeyID == "" {
		return nil, nil
	}
	if raw := strings.TrimSpace(getenv(EnvReloadInterval)); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d < time.Minute {
			return nil, fmt.Errorf("datakey: %s must be a duration of at least 1m", EnvReloadInterval)
		}
		cfg.ReloadInterval = d
	}
	return cfg, nil
}

// Load builds the keyring from the environment and loads every key in the
// key table.
//
// It returns (nil, nil) when encryption is not configured. It returns an
// error when the configuration is invalid, or the table holds keys and none
// of them unwraps; callers must refuse to start. Individual rows that do not
// unwrap are logged and skipped. An empty key table is not an
// error: HasKey stays false until the key service adds a key and the next
// reload picks it up.
func Load(ctx context.Context, opts Options) (*Keyring, error) {
	cfg, err := ParseConfig(opts.Getenv)
	if err != nil || cfg == nil {
		return nil, err
	}
	if opts.Store == nil {
		return nil, errors.New("datakey: no key store")
	}
	newKMS := opts.NewKMS
	if newKMS == nil {
		newKMS = defaultKMS
	}
	client, err := newKMS(ctx)
	if err != nil {
		return nil, fmt.Errorf("datakey: build KMS client: %w", err)
	}
	k := newKeyring()
	k.loader = &loader{
		store:    opts.Store,
		kms:      client,
		kmsKeyID: cfg.KMSKeyID,
		interval: cfg.ReloadInterval,
		retry:    retryInterval,
	}
	if err := k.loader.reload(ctx, k, true); err != nil {
		return nil, err
	}
	return k, nil
}

// Run polls the key table until ctx is done, so every process picks up a key
// the key service added. A failed poll keeps the keys already loaded.
func (k *Keyring) Run(ctx context.Context) {
	if k == nil || k.loader == nil {
		return
	}
	timer := time.NewTimer(k.loader.interval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			reloadCtx, cancel := context.WithTimeout(ctx, reloadTimeout)
			err := k.loader.reload(reloadCtx, k, false)
			cancel()
			if err != nil {
				slog.Error("data keys: key table reload failed; keeping the loaded keys", "error", err)
			}
			timer.Reset(k.loader.nextPoll(k, err))
		}
	}
}

// Reload reloads the key table now.
func (k *Keyring) Reload(ctx context.Context) error {
	if k == nil || k.loader == nil {
		return nil
	}
	return k.loader.reload(ctx, k, false)
}

type loader struct {
	store    KeyStore
	kms      KMSDecrypter
	kmsKeyID string
	interval time.Duration
	retry    time.Duration

	mu             sync.Mutex // serialises reloads
	lastMissReload time.Time
}

// nextPoll is the delay before the next poll: the retry interval after a
// failed read or while a key in the table is not loaded, the poll interval
// otherwise.
func (l *loader) nextPoll(k *Keyring, err error) time.Duration {
	set := k.keys.Load()
	if err != nil || len(set.boxes) != len(set.listed) {
		return min(l.retry, l.interval)
	}
	return l.interval
}

// reloadForMiss reloads the key table after a read named keyID, which is not
// loaded, at most once per missReloadInterval. The check runs under the
// reload lock: concurrent callers that hit the same new key wait for the
// first caller's reload and then find the key loaded, so a burst of misses
// costs one key table read and one kms:Decrypt per new key.
//
//txconn:ignore the server gives the key table its own pool (newDataKeyDBPool)
func (l *loader) reloadForMiss(k *Keyring, keyID uint32) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if k.keys.Load().boxes[keyID] != nil || time.Since(l.lastMissReload) < missReloadInterval {
		return
	}
	l.lastMissReload = time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), reloadTimeout)
	defer cancel()
	if err := l.reloadLocked(ctx, k, false); err != nil {
		slog.Error("data keys: key table reload after an unknown key id failed", "error", err)
	}
}

// reload reads the key table and swaps in the new key set. Keys already in
// memory are reused; only new rows are unwrapped. The table is append-only,
// so a loaded key whose row is missing is kept (and logged) rather than
// dropped: values sealed with it must stay readable. A row that fails to
// unwrap is logged and skipped, and the sealing key is the highest id that did
// unwrap, so a broken row never becomes the sealing key. In strict mode
// (startup) the table holding keys of which none unwraps is an error.
func (l *loader) reload(ctx context.Context, k *Keyring, strict bool) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.reloadLocked(ctx, k, strict)
}

// reloadLocked is reload with l.mu held.
func (l *loader) reloadLocked(ctx context.Context, k *Keyring, strict bool) error {

	rows, err := l.store.ListDataEncryptionKeys(ctx)
	if err != nil {
		return fmt.Errorf("datakey: read key table: %w", err)
	}
	current := k.keys.Load()
	var firstErr error
	next := &keySet{boxes: make(map[uint32]*secretbox.Box, len(rows)), listed: make(map[uint32]bool, len(rows))}
	for _, row := range rows {
		if row.ID <= 0 {
			continue
		}
		id := uint32(row.ID)
		next.listed[id] = true
		if id > next.newest {
			next.newest = id
		}
		box := current.boxes[id]
		if box == nil {
			box, err = l.unwrap(ctx, id, row.WrappedKey)
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				slog.Error("data keys: skipping a key that cannot be unwrapped", "key_id", id, "error", err)
				continue
			}
		}
		next.boxes[id] = box
		if id > next.latest {
			next.latest = id
		}
	}
	if strict && len(next.listed) > 0 && len(next.boxes) == 0 {
		// Not one key unwraps: KMS or the server's KMS access is broken, so
		// nothing sealed can be read. A single bad row is skipped instead:
		// the table is append-only, so refusing to start over it would block
		// every later start for good.
		return firstErr
	}
	for id, box := range current.boxes {
		if next.listed[id] {
			continue
		}
		slog.Error("data keys: a loaded key is missing from the key table; keeping it", "key_id", id)
		next.boxes[id] = box
		next.listed[id] = true
		next.newest = max(next.newest, id)
		next.latest = max(next.latest, id)
	}
	k.keys.Store(next)
	if next.latest != current.latest || len(next.boxes) != len(current.boxes) || next.newest != current.newest {
		slog.Info("data keys loaded", "keys", len(next.boxes), "latest_key_id", next.latest, "newest_key_id", next.newest)
	}
	if next.latest < next.newest {
		slog.Error("data keys: the newest key is not loaded; new values are sealed with an older key until it is",
			"newest_key_id", next.newest, "latest_key_id", next.latest)
	}
	return nil
}

func (l *loader) unwrap(ctx context.Context, id uint32, wrapped []byte) (*secretbox.Box, error) {
	if len(wrapped) == 0 {
		return nil, fmt.Errorf("datakey: data key %d has no wrapped key", id)
	}
	out, err := l.kms.Decrypt(ctx, &kms.DecryptInput{
		CiphertextBlob:    wrapped,
		KeyId:             aws.String(l.kmsKeyID),
		EncryptionContext: KMSEncryptionContext(id),
	})
	if err != nil {
		// The SDK error names the operation and the AWS error code, never the
		// blob or the plaintext.
		return nil, fmt.Errorf("datakey: KMS Decrypt of data key %d failed: %w", id, err)
	}
	if out == nil {
		return nil, fmt.Errorf("datakey: KMS Decrypt of data key %d returned no plaintext", id)
	}
	defer clear(out.Plaintext)
	if len(out.Plaintext) != secretbox.KeySize {
		return nil, fmt.Errorf("datakey: data key %d must be %d bytes, got %d", id, secretbox.KeySize, len(out.Plaintext))
	}
	return secretbox.New(out.Plaintext)
}

func defaultKMS(ctx context.Context) (KMSDecrypter, error) {
	cfg, err := awsconfig.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	return kms.NewFromConfig(cfg), nil
}
