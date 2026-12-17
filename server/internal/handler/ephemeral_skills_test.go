package handler

import (
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

func TestExtractEphemeralSkillRequests(t *testing.T) {
	senderA, err := util.ParseUUID("11111111-1111-4111-8111-111111111111")
	if err != nil {
		t.Fatal(err)
	}
	senderB, err := util.ParseUUID("22222222-2222-4222-8222-222222222222")
	if err != nil {
		t.Fatal(err)
	}
	boundID := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	ephemeralA := "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	ephemeralB := "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
	quotedID := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

	candidates := []memberSkillCandidate{
		{
			senderID: senderA,
			content: "> [/quoted](slash://skill/" + quotedID + ")\n\n" +
				"`[$inline-code](slash://skill/" + quotedID + ")`\n\n" +
				"Use [/bound](slash://skill/" + boundID + ") and [$ephA](slash://skill/" + ephemeralA + ") and [/ephA-dup](slash://skill/" + ephemeralA + ")",
		},
		{
			senderID: senderB,
			content:  "Also run [$ephA](slash://skill/" + ephemeralA + ") and [/ephB](slash://skill/" + ephemeralB + ") and [$bad](slash://skill/not-a-uuid)",
		},
		{
			senderID: pgtype.UUID{}, // invalid sender must be skipped
			content:  "[$ephB](slash://skill/" + ephemeralB + ")",
		},
	}

	alreadyBound := map[string]bool{boundID: true}
	reqs := extractEphemeralSkillRequests(candidates, alreadyBound, nil)
	if len(reqs) != 3 {
		t.Fatalf("got %d requests, want 3: %+v", len(reqs), reqs)
	}
	if reqs[0].rawID != ephemeralA || reqs[0].senderID != senderA {
		t.Errorf("reqs[0] = %+v, want (%s, senderA)", reqs[0], ephemeralA)
	}
	if reqs[1].rawID != ephemeralA || reqs[1].senderID != senderB {
		t.Errorf("reqs[1] = %+v, want (%s, senderB)", reqs[1], ephemeralA)
	}
	if reqs[2].rawID != ephemeralB || reqs[2].senderID != senderB {
		t.Errorf("reqs[2] = %+v, want (%s, senderB)", reqs[2], ephemeralB)
	}

	filtered := extractEphemeralSkillRequests(candidates, alreadyBound, map[string]bool{ephemeralB: true})
	if len(filtered) != 1 || filtered[0].rawID != ephemeralB {
		t.Fatalf("filtered = %+v, want only %s", filtered, ephemeralB)
	}
}
