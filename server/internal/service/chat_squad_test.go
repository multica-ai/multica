package service

import (
	"testing"

	"github.com/multica-ai/multica/server/internal/util"
)

func TestSquadChatAssignmentRequiresStandaloneAgentMention(t *testing.T) {
	const id = "11111111-1111-4111-8111-111111111111"
	const mention = "[@Reviewer](mention://agent/" + id + ")"
	agent, body := squadChatAssignment(mention + "\r\nReview this.\nCheck the tests.")
	if util.UUIDToString(agent) != id || body != "Review this.\nCheck the tests." {
		t.Fatalf("unexpected assignment %v %q", agent, body)
	}
	for _, input := range []string{mention, mention + "\n ", mention + " in the docs\nExplanation", "See " + mention + "\nExample", "> " + mention + "\nQuoted", "`" + mention + "`\nExample", mention + " " + mention + "\nAmbiguous", "[@User](mention://member/" + id + ")\nHello", "[@Reviewer](mention://agent/abc)\nInvalid"} {
		if agent, _ := squadChatAssignment(input); agent.Valid {
			t.Errorf("unexpected handoff from %q", input)
		}
	}
}
