package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestGetRuntimeUsage_SumsProviderCredits pins the runtime KPI credit figure to
// provider-reported credits summed from the raw task_usage detail (the hourly
// rollup does not carry credits): the period total is the sum of the underlying
// runs (including two issues on the same runtime), a reported zero stays
// distinct from "not reported", different providers' credit units never merge,
// and a token-only history is never re-priced as credits. Token totals still
// come from the hourly rollup, so the test recomputes it to materialise them.
func TestGetRuntimeUsage_SumsProviderCredits(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := dbfx.Runtime(t, "Agents API credit analytics", testutil.Cols{"provider": agentsAPIProviderID})
	agentID := dbfx.Agent(t, "Credit analytics agent", runtimeID)
	issueA := dbfx.Issue(t, "First credit report")
	issueB := dbfx.Issue(t, "Second credit report")

	now := pinDayWindowClock(t, time.Now().UTC())
	today := time.Date(now.Year(), now.Month(), now.Day(), 10, 0, 0, 0, time.UTC)
	tenDaysAgo := today.Add(-10 * 24 * time.Hour)
	insertTask := func(issueID string, at time.Time) string {
		var taskID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (agent_id, issue_id, runtime_id, status, created_at)
			VALUES ($1, $2, $3, 'completed', $4)
			RETURNING id
		`, agentID, issueID, runtimeID, at).Scan(&taskID); err != nil {
			t.Fatalf("insert task: %v", err)
		}
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM task_usage WHERE task_id = $1`, taskID)
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE id = $1`, taskID)
		})
		return taskID
	}
	recordUsage := func(taskID, provider, model string, input, output int64, credits *int64, at time.Time) {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, credits_micros, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7)
		`, taskID, provider, model, input, output, credits, at); err != nil {
			t.Fatalf("insert task_usage: %v", err)
		}
	}
	credits := func(micros int64) *int64 { return &micros }
	// Drop stale rollup rows from a previous interrupted run before the recompute
	// so a leftover bucket cannot inflate the totals.
	cleanupBuckets := func() {
		testPool.Exec(context.Background(),
			`DELETE FROM task_usage_hourly WHERE runtime_id = $1 AND model LIKE 'credit-analytics-test-%'`, runtimeID)
	}
	cleanupBuckets()
	t.Cleanup(cleanupBuckets)
	// Same provider+model, same day, two issues across two hours → one daily
	// bucket worth 1.5 + 2.5 = 4 credits.
	recordUsage(insertTask(issueA, today), "agents_api", "credit-analytics-test-agents-api", 0, 1000, credits(1_500_000), today)
	recordUsage(insertTask(issueB, today.Add(time.Hour)), "agents_api", "credit-analytics-test-agents-api", 0, 2000, credits(2_500_000), today.Add(time.Hour))
	// Same provider/model ten days ago → outside the 7d window, inside 30d.
	recordUsage(insertTask(issueA, tenDaysAgo), "agents_api", "credit-analytics-test-agents-api", 0, 500, credits(3_000_000), tenDaysAgo)
	// A provider that reported an explicit zero — distinct from unreported.
	recordUsage(insertTask(issueA, today), "agents_api", "credit-analytics-test-agents-zero", 0, 100, credits(0), today)
	// An Agents API run that reported no credits at all.
	recordUsage(insertTask(issueB, today), "agents_api", "credit-analytics-test-agents-unreported", 0, 100, nil, today)
	// A different provider's credits must not fold into the Agents API total.
	recordUsage(insertTask(issueA, today), "qoder_cloud", "credit-analytics-test-qoder", 0, 400, credits(5_000_000), today)
	// Historical token-only row: no credits reported, never converted.
	recordUsage(insertTask(issueA, today), "anthropic", "credit-analytics-test-anthropic", 1000, 500, nil, today)

	fetch := func(days string) []RuntimeUsageResponse {
		w := httptest.NewRecorder()
		req := newRequest("GET", "/api/runtimes/"+runtimeID+"/usage?days="+days+"&tz=UTC", nil)
		req = withURLParam(req, "runtimeId", runtimeID)
		testHandler.GetRuntimeUsage(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("GetRuntimeUsage days=%s: expected 200, got %d: %s", days, w.Code, w.Body.String())
		}
		var resp []RuntimeUsageResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return resp
	}
	sumCreditsByModel := func(resp []RuntimeUsageResponse, model string) (sum int64, reported bool, rows int) {
		for _, r := range resp {
			if r.Model != model {
				continue
			}
			rows++
			if r.CreditsMicros != nil {
				reported = true
				sum += *r.CreditsMicros
			}
		}
		return sum, reported, rows
	}

	// Credit-only runs must appear even before the first hourly rollup.
	if got, reported, _ := sumCreditsByModel(fetch("7"), "credit-analytics-test-agents-api"); !reported || got != 4_000_000 {
		t.Fatalf("unrolled credits = %d, reported=%v", got, reported)
	}
	for _, path := range []string{"daily", "by-agent", "by-squad"} {
		w := httptest.NewRecorder()
		req := newRequest("GET", "/api/dashboard/usage/"+path+"?days=7&tz=UTC", nil)
		switch path {
		case "daily":
			testHandler.GetDashboardUsageDaily(w, req)
		case "by-agent":
			testHandler.GetDashboardUsageByAgent(w, req)
		case "by-squad":
			testHandler.GetDashboardUsageBySquad(w, req)
		}
		var rows []RuntimeUsageResponse
		if err := json.Unmarshal(w.Body.Bytes(), &rows); w.Code != http.StatusOK || err != nil {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if sum, reported, _ := sumCreditsByModel(rows, "credit-analytics-test-agents-api"); !reported || sum != 4_000_000 {
			t.Errorf("%s: expected 4 credits, got %d (reported=%v)", path, sum, reported)
		}
		if got, reported, _ := sumCreditsByModel(rows, "credit-analytics-test-qoder"); !reported || got != 5_000_000 {
			t.Errorf("%s: missing QCA credits", path)
		}
	}
	if _, err := testPool.Exec(ctx, `
		SELECT rollup_task_usage_hourly_window('-infinity'::timestamptz, 'infinity'::timestamptz)
	`); err != nil {
		t.Fatalf("rollup window: %v", err)
	}

	thirty := fetch("30")
	// Every run in the period adds up: today's two issues (4 credits) plus the
	// ten-day-old run (3 credits) = 7 credits, across two date buckets.
	if got, reported, _ := sumCreditsByModel(thirty, "credit-analytics-test-agents-api"); !reported || got != 7_000_000 {
		t.Errorf("days=30 agents_api credits: expected reported 7000000 micros, got %d (reported=%v)", got, reported)
	}

	seven := fetch("7")
	// The ten-day-old run falls outside 7 days; today's two issues remain.
	if got, reported, _ := sumCreditsByModel(seven, "credit-analytics-test-agents-api"); !reported || got != 4_000_000 {
		t.Errorf("days=7 agents_api credits: expected reported 4000000 micros (cross-boundary run excluded), got %d (reported=%v)", got, reported)
	}
	if _, _, rows := sumCreditsByModel(seven, "credit-analytics-test-agents-api"); rows == 0 {
		t.Errorf("days=7: expected today's agents_api bucket to remain in the window")
	}
	// A reported zero survives as a pointer to 0 (present, not omitted).
	if got, reported, rows := sumCreditsByModel(thirty, "credit-analytics-test-agents-zero"); rows == 0 || !reported || got != 0 {
		t.Errorf("reported zero: expected a present 0-credit row, got rows=%d reported=%v sum=%d", rows, reported, got)
	}

	// An unreported Agents API run omits the field entirely.
	if _, reported, rows := sumCreditsByModel(thirty, "credit-analytics-test-agents-unreported"); rows == 0 || reported {
		t.Errorf("unreported run: expected rows>0 with no credits field, got rows=%d reported=%v", rows, reported)
	}

	// Another provider's credits stay in their own unit.
	if got, reported, _ := sumCreditsByModel(thirty, "credit-analytics-test-qoder"); !reported || got != 5_000_000 {
		t.Errorf("qoder runtime stats must report their own credits, got %d (reported=%v)", got, reported)
	}

	// Historical token-only usage keeps its tokens and gains no credits.
	var anthropic *RuntimeUsageResponse
	for i := range thirty {
		if thirty[i].Model == "credit-analytics-test-anthropic" {
			anthropic = &thirty[i]
		}
	}
	if anthropic == nil {
		t.Fatalf("expected the token-only anthropic row in the response")
	}
	if anthropic.CreditsMicros != nil {
		t.Errorf("token-only history must not be re-priced as credits, got %d", *anthropic.CreditsMicros)
	}
	if anthropic.InputTokens != 1000 || anthropic.OutputTokens != 500 {
		t.Errorf("token-only history lost its tokens: input=%d output=%d", anthropic.InputTokens, anthropic.OutputTokens)
	}
}
