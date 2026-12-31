package handler

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
)

// MUL-11239: the ordered snippet aggregate sorts every scanned comment by
// (issue_id, created_at, id). When the aggregates read the lowered comment body,
// PostgreSQL carried that body into the sort, and a large workspace spilled
// about one copy of all its comment text to temp files on every search. This
// asserts on the real plan that only narrow columns of matching comments reach
// the aggregation.
func TestBuildSearchQuery_CommentAggregationInputExcludesLoweredContent(t *testing.T) {
	cases := []struct {
		name          string
		phrase        string
		includeClosed bool
	}{
		{name: "single term", phrase: "needle", includeClosed: true},
		{name: "multi term excluding closed", phrase: "needle haystack", includeClosed: false},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			var terminal []string
			if !tt.includeClosed {
				terminal = []string{"done", "cancelled"}
			}
			query, args := buildSearchQuery(tt.phrase, splitSearchTerms(tt.phrase), 0, false, tt.includeClosed, terminal, pgtype.UUID{})
			args[3] = testWorkspaceID
			args[len(args)-2] = 20
			args[len(args)-1] = 0

			var raw []byte
			if err := testPool.QueryRow(context.Background(), "EXPLAIN (VERBOSE, FORMAT JSON) "+query, args...).Scan(&raw); err != nil {
				t.Fatalf("explain search query: %v\n%s", err, query)
			}
			var plan []struct {
				Plan searchPlanNode `json:"Plan"`
			}
			if err := json.Unmarshal(raw, &plan); err != nil {
				t.Fatalf("decode plan: %v", err)
			}

			cte := plan[0].Plan.find(func(n *searchPlanNode) bool { return n.SubplanName == "CTE comment_matches" })
			if cte == nil {
				t.Fatalf("plan has no comment_matches CTE:\n%s", raw)
			}
			agg := cte.find(func(n *searchPlanNode) bool { return n.NodeType == "Aggregate" })
			if agg == nil || len(agg.Plans) == 0 {
				t.Fatalf("comment_matches has no aggregate input:\n%s", raw)
			}
			filtered := false
			for i := range agg.Plans {
				input := &agg.Plans[i]
				for _, column := range input.Output {
					lowered := strings.ToLower(column)
					if strings.Contains(lowered, "lower") || strings.Contains(lowered, "content") {
						t.Fatalf("comment aggregation input %s carries %q; only narrow per-comment flags may reach it:\n%s", input.NodeType, column, raw)
					}
				}
				// Comments matching no pattern are dropped below the aggregate, so
				// the sort scales with matches rather than all workspace comments.
				if input.find(func(n *searchPlanNode) bool { return strings.Contains(n.Filter, "comment_rows.phrase") }) != nil {
					filtered = true
				}
			}
			if !filtered {
				t.Fatalf("comment aggregation input is not filtered to matching comments:\n%s", raw)
			}
		})
	}
}

type searchPlanNode struct {
	NodeType     string           `json:"Node Type"`
	SubplanName  string           `json:"Subplan Name"`
	RelationName string           `json:"Relation Name"`
	IndexName    string           `json:"Index Name"`
	ActualLoops  float64          `json:"Actual Loops"`
	Filter       string           `json:"Filter"`
	Output       []string         `json:"Output"`
	Plans        []searchPlanNode `json:"Plans"`
}

func (n *searchPlanNode) find(match func(*searchPlanNode) bool) *searchPlanNode {
	if match(n) {
		return n
	}
	for i := range n.Plans {
		if found := n.Plans[i].find(match); found != nil {
			return found
		}
	}
	return nil
}
