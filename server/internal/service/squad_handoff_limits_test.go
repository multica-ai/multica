package service

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResolveSquadHandoffLimits(t *testing.T) {
	squad := func(round, daily int32) db.Squad {
		var s db.Squad
		if round > 0 {
			s.HandoffRoundLimit = pgtype.Int4{Int32: round, Valid: true}
		}
		if daily > 0 {
			s.HandoffDailyLimit = pgtype.Int4{Int32: daily, Valid: true}
		}
		return s
	}
	cases := []struct {
		name     string
		squad    db.Squad
		settings string
		want     SquadHandoffLimits
	}{
		{name: "defaults", squad: squad(0, 0), want: SquadHandoffLimits{3, 20}},
		{name: "workspace", squad: squad(0, 0), settings: `{"squad_handoff_round_limit":5,"squad_handoff_daily_limit":100}`, want: SquadHandoffLimits{5, 100}},
		{name: "squad overrides workspace", squad: squad(7, 0), settings: `{"squad_handoff_round_limit":5,"squad_handoff_daily_limit":100}`, want: SquadHandoffLimits{7, 100}},
		{name: "no upper bound", squad: squad(0, 100000), want: SquadHandoffLimits{3, 100000}},
		{name: "invalid workspace values fall back", squad: squad(0, 0), settings: `{"squad_handoff_round_limit":0,"squad_handoff_daily_limit":"50"}`, want: SquadHandoffLimits{3, 20}},
		{name: "fraction falls back", squad: squad(0, 0), settings: `{"squad_handoff_round_limit":2.5}`, want: SquadHandoffLimits{3, 20}},
		{name: "malformed settings", squad: squad(4, 0), settings: `not json`, want: SquadHandoffLimits{4, 20}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveSquadHandoffLimits(tc.squad, []byte(tc.settings)); got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}
