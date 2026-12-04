//go:build personal

package pgxpool

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func TestNativeQueryPlans(t *testing.T) {
	filename := os.Getenv("MULTICA_SQLITE_PLAN_FILE")
	if filename == "" {
		t.Skip("native build supplies freshly compiled SQL plans")
	}
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	var translations map[string]string
	if err := json.Unmarshal(data, &translations); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pool, err := New(ctx, "sqlite:"+t.TempDir()+"/queries.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var sources []string
	for source := range translations {
		sources = append(sources, source)
	}
	sort.Strings(sources)
	checked, materialized, failures, formatted := 0, 0, 0, 0
	for _, source := range sources {
		named := strings.HasPrefix(strings.TrimSpace(source), "-- name:")
		body := translations[source]
		if !named && strings.Contains(body, "/*native-fragment*/") {
			continue
		}
		if strings.HasPrefix(body, "-- native-sqlite:") {
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(body, "-- native-sqlite:"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "%[") {
				formatted++
				continue
			}
		}
		if !named && (strings.Contains(translations[source], "%[") || !regexp.MustCompile(`(?i)^\s*(SELECT|WITH|INSERT|UPDATE|DELETE)\b`).MatchString(source)) {
			continue
		}
		query, err := readPlan(translations[source])
		if err != nil {
			t.Fatal(err)
		}
		var temporary []string
		for _, step := range query.Steps {
			args := make([]any, parameterCount(step.SQL))
			rows, err := conn.QueryContext(ctx, "EXPLAIN "+step.SQL, args...)
			if err != nil {
				t.Errorf("%s step %s: %v\nSQL: %s", strings.SplitN(strings.TrimSpace(source), "\n", 2)[0], step.Name, err, step.SQL)
				failures++
				break
			}
			rows.Close()
			checked++
			if step.Name != "" {
				if len(step.Columns) == 0 {
					t.Errorf("missing columns for %s: %s", step.Name, source)
					failures++
					break
				}
				var columns []string
				for _, name := range step.Columns {
					columns = append(columns, quote(name))
				}
				if _, err := conn.ExecContext(ctx, "CREATE TEMP TABLE "+quote(step.Name)+" ("+strings.Join(columns, ",")+")"); err != nil {
					t.Fatal(err)
				}
				temporary = append(temporary, step.Name)
			}
		}
		if len(query.Steps) > 0 {
			materialized++
		}
		statement := query.SQL
		if query.Lock != nil {
			statement = query.Lock.SQL
		}
		args := make([]any, parameterCount(statement))
		rows, err := conn.QueryContext(ctx, "EXPLAIN "+statement, args...)
		if err == nil {
			rows.Close()
		} else {
			failures++
			name := strings.SplitN(strings.TrimSpace(source), "\n", 2)[0]
			t.Errorf("%s: %v\nSQL: %s", name, err, statement)
		}
		checked++
		for i := len(temporary) - 1; i >= 0; i-- {
			if _, err := conn.ExecContext(ctx, "DROP TABLE "+quote(temporary[i])); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("prepared %d native statements including %d materialized plans; %d formatted templates require call-site execution; %d failures", checked, materialized, formatted, failures)
}

var parameterPattern = regexp.MustCompile(`\?([0-9]+)`)

func TestUsageRollupRecomputesDirtyBucket(t *testing.T) {
	filename := os.Getenv("MULTICA_SQLITE_PLAN_FILE")
	if filename == "" {
		t.Skip("requires compiled local plans")
	}
	b, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	plans := map[string]string{}
	if err := json.Unmarshal(b, &plans); err != nil {
		t.Fatal(err)
	}
	query := plans["SELECT rollup_task_usage_hourly_window($1::timestamptz, $2::timestamptz)"]
	if query == "" {
		t.Fatal("missing rollup window")
	}
	ctx := context.Background()
	p, err := New(ctx, "sqlite:"+t.TempDir()+"/usage.sqlite")
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, sql := range []string{
		"INSERT INTO agent(id,workspace_id,name,runtime_mode) VALUES('a','w','Test agent','local')",
		"INSERT INTO agent_task_queue(id,runtime_id,agent_id) VALUES('t','r','a')",
		`INSERT INTO task_usage(task_id,provider,model,input_tokens,output_tokens,created_at,updated_at)
VALUES('t','codex','fixture',123,37,'2024-04-23 17:18:00.000000+00:00','2024-04-23 17:19:00.000000+00:00')`,
	} {
		if _, err = p.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	window := func(from, to string) int64 {
		t.Helper()
		var n int64
		if err := p.QueryRow(ctx, query, from, to).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	from, to := "2024-04-23 17:00:00+00:00", "2024-04-23 18:00:00+00:00"
	if n := window(from, to); n != 1 {
		t.Fatalf("rollup updated %d buckets", n)
	}
	var in, out, total int64
	if err := p.QueryRow(ctx, "SELECT input_tokens,output_tokens,event_count FROM task_usage_hourly").Scan(&in, &out, &total); err != nil || in != 123 || out != 37 || total != 1 {
		t.Fatalf("usage=(%d,%d,%d), err=%v", in, out, total, err)
	}
	if _, err = p.Exec(ctx, "DELETE FROM task_usage WHERE task_id='t'"); err != nil {
		t.Fatal(err)
	}
	if n := window(to, "2099-01-01 00:00:00+00:00"); n != 1 {
		t.Fatalf("expected deleted dirty bucket, got %d", n)
	}
	if err := p.QueryRow(ctx, "SELECT count(*) FROM task_usage_hourly").Scan(&total); err != nil || total != 0 {
		t.Fatalf("stale buckets: %d, err=%v", total, err)
	}
}

func parameterCount(sql string) int {
	max := 0
	for _, match := range parameterPattern.FindAllStringSubmatch(sql, -1) {
		value, err := strconv.Atoi(match[1])
		if err != nil {
			panic(fmt.Sprintf("invalid generated parameter: %s", match[1]))
		}
		if value > max {
			max = value
		}
	}
	return max
}
