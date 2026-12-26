package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// titleSearchTrigramRetirements pairs each fallback that migrations 870–872
// retire with the historical migration that built it and the bigram index that
// must be usable first. preferredDDL is migration 036 / 039's index with the
// operator class left as %s, so CI without pg_bigm can build a stand-in of the
// same shape.
var titleSearchTrigramRetirements = []struct {
	version      string
	fallbackUp   string
	fallback     string
	preferred    usableIndexRequirement
	preferredDDL string
}{
	{
		version:      "870_drop_issue_title_trgm_index",
		fallbackUp:   "138_issue_title_trgm_index",
		fallback:     "idx_issue_title_trgm",
		preferred:    issueTitleBigramIndex,
		preferredDDL: `CREATE INDEX idx_issue_title_bigm ON issue USING gin (LOWER(title) %s)`,
	},
	{
		version:      "871_drop_project_title_trgm_index",
		fallbackUp:   "141_project_title_trgm_index",
		fallback:     "idx_project_title_trgm",
		preferred:    projectTitleBigramIndex,
		preferredDDL: `CREATE INDEX idx_project_title_bigm ON project USING gin (LOWER(title) %s)`,
	},
	{
		version:      "872_drop_project_description_trgm_index",
		fallbackUp:   "142_project_description_trgm_index",
		fallback:     "idx_project_description_trgm",
		preferred:    projectDescriptionBigramIndex,
		preferredDDL: `CREATE INDEX idx_project_description_bigm ON project USING gin (LOWER(COALESCE(description, '')) %s)`,
	},
}

func TestTitleSearchTrigramFallbackRetirementRegistration(t *testing.T) {
	t.Parallel()
	for _, r := range titleSearchTrigramRetirements {
		if upMigrationConditions[r.version] == nil {
			t.Errorf("%s: drops a search fallback without an up condition", r.version)
		}
		// Rollback restores the pre-migration state, which had the fallback
		// everywhere, so it must not be gated.
		if downMigrationConditions[r.version] != nil {
			t.Errorf("%s: fallback rollback must be unconditional", r.version)
		}
		if got := concurrentDownIndexCleanups[r.version]; got != r.fallback {
			t.Errorf("%s: down cleanup = %q, want %q", r.version, got, r.fallback)
		}
	}
}

func TestTitleSearchTrigramFallbackRetirement(t *testing.T) {
	t.Parallel()
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	// A cleanup, not a defer: the cases below are parallel, so they run after
	// this function has returned.
	t.Cleanup(cancel)

	createTestExtension(t, ctx, adminPool, "pg_trgm")
	pgBigmUsable := installExtensionIfAvailable(t, ctx, adminPool, "pg_bigm")

	tests := []struct {
		name string
		// preferredOpclass selects the bigram indexes the fixture starts with:
		// "" builds none, "gin" builds usable ones, and "btree" builds
		// same-named B-trees that must not count as usable.
		preferredOpclass  string
		wantFallbackAfter bool
		interruptRollback bool
	}{
		{
			name:              "pg_bigm-less database keeps its fallbacks",
			wantFallbackAfter: true,
		},
		{
			name:              "usable bigram indexes retire the fallbacks",
			preferredOpclass:  "gin",
			interruptRollback: true,
		},
		{
			name:              "same-named but drifted bigram indexes keep the fallbacks",
			preferredOpclass:  "btree",
			wantFallbackAfter: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			schema := createScratchSchema(t, ctx, adminPool, "migrate_title_search_trgm_")
			pool := openTestPoolWithSearchPath(t, schema+", public")
			for _, statement := range []string{
				`CREATE TABLE issue (id BIGSERIAL PRIMARY KEY, title TEXT NOT NULL)`,
				`CREATE TABLE project (id BIGSERIAL PRIMARY KEY, title TEXT NOT NULL, description TEXT)`,
			} {
				if _, err := pool.Exec(ctx, statement); err != nil {
					t.Fatalf("create fixture table: %v", err)
				}
			}

			// pg_bigm is absent from CI's Postgres image, so a gin_trgm_ops
			// index under the bigram name stands in for it there. The
			// expression always comes from the production requirement, which
			// keeps it checked against migrations 036 and 039's DDL.
			opclass, extension := "gin_bigm_ops", "pg_bigm"
			if !pgBigmUsable {
				opclass, extension = "gin_trgm_ops", "pg_trgm"
			}
			conditions := map[string]migrationCondition{}
			var history, retirements []string
			for _, r := range titleSearchTrigramRetirements {
				switch tt.preferredOpclass {
				case "gin":
					if _, err := pool.Exec(ctx, fmt.Sprintf(r.preferredDDL, opclass)); err != nil {
						t.Fatalf("create preferred fixture index: %v", err)
					}
				case "btree":
					btreeDDL := strings.Replace(fmt.Sprintf(r.preferredDDL, ""), "USING gin ", "", 1)
					if _, err := pool.Exec(ctx, btreeDDL); err != nil {
						t.Fatalf("create drifted fixture index: %v", err)
					}
				}
				requirement := r.preferred
				requirement.IndexRegclass = schema + "." + unqualified(r.preferred.IndexRegclass)
				requirement.TableRegclass = schema + "." + unqualified(r.preferred.TableRegclass)
				requirement.OperatorClass = opclass
				requirement.Extension = extension
				conditions[r.version] = whenIndexUsable(requirement)
				history = append(history, r.fallbackUp)
				retirements = append(retirements, r.version)
			}

			options := runOptions{
				Direction:             "up",
				Files:                 realMigrationFiles(t, append(history, retirements...), "up"),
				SchemaMigrationsTable: schema + ".schema_migrations",
				AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
				Hooks:                 hooksForDirection("up"),
				Conditions:            conditions,
			}
			if err := runMigrations(ctx, pool, options); err != nil {
				t.Fatalf("apply fallback retirement: %v", err)
			}
			for _, r := range titleSearchTrigramRetirements {
				assertIndexExists(t, pool, schema, r.fallback, tt.wantFallbackAfter)
				if tt.preferredOpclass != "" {
					assertIndexExists(t, pool, schema, unqualified(r.preferred.IndexRegclass), true)
				}
				assertMigrationVersionRecorded(t, ctx, pool, schema, r.version, true)
			}

			if tt.interruptRollback {
				// A rollback interrupted mid-build leaves an INVALID fallback;
				// the registered cleanup must let the retry rebuild it.
				leaveInvalidConcurrentIndex(t, ctx, pool, "INSERT INTO issue (title) VALUES ('blocker')",
					`CREATE INDEX CONCURRENTLY idx_issue_title_trgm ON issue USING gin (LOWER(title) gin_trgm_ops)`)
				assertIndexValidity(t, pool, schema, "idx_issue_title_trgm", false)
			}

			if err := runMigrations(ctx, pool, runOptions{
				Direction:             "down",
				Files:                 realMigrationFiles(t, reversed(retirements), "down"),
				SchemaMigrationsTable: schema + ".schema_migrations",
				AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
				Hooks:                 hooksForDirection("down"),
				Conditions:            conditionsForDirection("down"),
			}); err != nil {
				t.Fatalf("roll back fallback retirement: %v", err)
			}
			for _, r := range titleSearchTrigramRetirements {
				assertIndexReadyAndValid(t, pool, schema, r.fallback, true)
				fallback := r.preferred
				fallback.IndexRegclass = schema + "." + r.fallback
				fallback.TableRegclass = schema + "." + unqualified(r.preferred.TableRegclass)
				fallback.OperatorClass = "gin_trgm_ops"
				fallback.Extension = "pg_trgm"
				assertRequirementUsable(t, ctx, pool, fallback)
				assertMigrationVersionRecorded(t, ctx, pool, schema, r.version, false)
			}
		})
	}
}

// TestTitleSearchBigramRequirementsMatchRealPGBigm checks the production
// requirements, operator class and extension included, against indexes built
// with migrations 036 and 039's exact DDL.
func TestTitleSearchBigramRequirementsMatchRealPGBigm(t *testing.T) {
	t.Parallel()
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	if !installExtensionIfAvailable(t, ctx, adminPool, "pg_bigm") {
		t.Skip("Postgres does not provide pg_bigm; install it to run the real-opclass integration test")
	}
	schema := createScratchSchema(t, ctx, adminPool, "migrate_title_search_bigm_")
	pool := openTestPoolWithSearchPath(t, schema+", public")
	for _, statement := range []string{
		`CREATE TABLE issue (id BIGSERIAL PRIMARY KEY, title TEXT NOT NULL)`,
		`CREATE TABLE project (id BIGSERIAL PRIMARY KEY, title TEXT NOT NULL, description TEXT)`,
		`CREATE INDEX idx_issue_title_bigm ON issue USING gin (LOWER(title) gin_bigm_ops)`,
		`CREATE INDEX idx_project_title_bigm ON project USING gin (LOWER(title) gin_bigm_ops)`,
		`CREATE INDEX idx_project_description_bigm ON project USING gin (LOWER(COALESCE(description, '')) gin_bigm_ops)`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("apply fixture statement: %v", err)
		}
	}
	for _, r := range titleSearchTrigramRetirements {
		requirement := r.preferred
		requirement.IndexRegclass = schema + "." + unqualified(r.preferred.IndexRegclass)
		requirement.TableRegclass = schema + "." + unqualified(r.preferred.TableRegclass)
		assertRequirementUsable(t, ctx, pool, requirement)
	}
}

func assertRequirementUsable(t *testing.T, ctx context.Context, pool *pgxpool.Pool, requirement usableIndexRequirement) {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	usable, err := indexIsUsable(ctx, conn, requirement)
	if err != nil {
		t.Fatalf("inspect %s: %v", requirement.IndexRegclass, err)
	}
	if !usable {
		t.Fatalf("%s does not match %+v", requirement.IndexRegclass, requirement)
	}
}

// leaveInvalidConcurrentIndex interrupts createIndex the way a real outage
// does: an open transaction holding blockingWrite on the same table blocks the
// build's wait phase until statement_timeout cancels it, which leaves
// indisvalid = false behind.
func leaveInvalidConcurrentIndex(t *testing.T, ctx context.Context, pool *pgxpool.Pool, blockingWrite, createIndex string) {
	t.Helper()
	blocker, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire blocker conn: %v", err)
	}
	defer blocker.Release()
	blockerTx, err := blocker.Begin(ctx)
	if err != nil {
		t.Fatalf("begin blocker tx: %v", err)
	}
	defer func() { _ = blockerTx.Rollback(ctx) }()
	if _, err := blockerTx.Exec(ctx, blockingWrite); err != nil {
		t.Fatalf("blocker write: %v", err)
	}

	builder, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire builder conn: %v", err)
	}
	defer builder.Release()
	if _, err := builder.Exec(ctx, "SET statement_timeout = '2s'"); err != nil {
		t.Fatalf("set statement_timeout: %v", err)
	}
	defer func() { _, _ = builder.Exec(ctx, "SET statement_timeout = DEFAULT") }()
	if _, err := builder.Exec(ctx, createIndex); err == nil {
		t.Fatal("interrupted concurrent build unexpectedly succeeded")
	}
}

// unqualified strips the production schema so a requirement can be pointed at
// a scratch schema.
func unqualified(regclass string) string {
	return strings.TrimPrefix(regclass, "public.")
}
