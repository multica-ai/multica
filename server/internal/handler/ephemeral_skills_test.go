package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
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

func TestEphemeralSkills_RestrictedSkillRequiresRunPrincipalAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Create two regular workspace members:
	// - senderMember: allowed to view the restricted skill
	// - outsiderMember: NOT allowed to view the restricted skill
	senderMember := dbfx.Insert(t, "user", testutil.Cols{
		"name":  "Ephemeral Sender",
		"email": "eph-sender-auth@multica.test",
	})
	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"user_id":      senderMember,
		"role":         "member",
	})
	outsiderMember := dbfx.Insert(t, "user", testutil.Cols{
		"name":  "Ephemeral Outsider",
		"email": "eph-outsider-auth@multica.test",
	})
	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"user_id":      outsiderMember,
		"role":         "member",
	})

	// Restricted skill created by senderMember (only senderMember & workspace admins can view it).
	restrictedSkill := dbfx.Insert(t, "skill", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"name":         "eph-restricted-secret",
		"description":  "Restricted skill",
		"content":      "secret instructions",
		"config":       testutil.Raw("'{}'::jsonb"),
		"created_by":   senderMember,
		"visibility":   "members",
		"visible_to":   []string{senderMember},
	})

	runtimeID := createClaimReclaimRuntime(t, ctx, "eph-restricted-runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "eph-restricted-agent")

	// Case 1: Agent owner is outsiderMember (no access to restrictedSkill), sender is senderMember (has access).
	dbfx.Exec(t, `UPDATE agent SET owner_id = $1 WHERE id = $2`, outsiderMember, agentID)

	commentID := dbfx.Insert(t, "comment", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issueID,
		"author_type":  "member",
		"author_id":    senderMember,
		"content":      "Please run [$eph-restricted-secret](slash://skill/" + restrictedSkill + ")",
	})
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeID,
		"issue_id":              issueID,
		"status":                "dispatched",
		"dispatched_at":         testutil.Raw("now()"),
		"trigger_comment_id":    commentID,
		"delivered_comment_ids": []string{commentID},
		"originator_user_id":    senderMember,
		"accountable_user_id":   senderMember,
	})

	taskRow, err := testHandler.Queries.GetAgentTask(ctx, mustTestUUID(t, taskID))
	if err != nil {
		t.Fatalf("GetAgentTask: %v", err)
	}
	candidates := []memberSkillCandidate{{
		senderID: mustTestUUID(t, senderMember),
		content:  "Please run [$eph-restricted-secret](slash://skill/" + restrictedSkill + ")",
	}}

	// Slim (SkillRefs) claim path must refuse restricted skill when agent owner lacks access.
	respSlim := AgentTaskResponse{Agent: &TaskAgentData{ID: agentID}}
	if n, err := testHandler.attachClaimEphemeralSkills(ctx, &taskRow, mustTestUUID(t, testWorkspaceID), mustTestUUID(t, outsiderMember), &respSlim, candidates, true); err != nil {
		t.Fatalf("attachClaimEphemeralSkills slim: %v", err)
	} else if n != 0 || len(respSlim.Agent.SkillRefs) != 0 {
		t.Fatalf("slim claim attached restricted skill when agent owner lacks access: n=%d refs=%+v", n, respSlim.Agent.SkillRefs)
	}

	// Legacy (Skills) claim path must also refuse it.
	respLegacy := AgentTaskResponse{Agent: &TaskAgentData{ID: agentID}}
	if n, err := testHandler.attachClaimEphemeralSkills(ctx, &taskRow, mustTestUUID(t, testWorkspaceID), mustTestUUID(t, outsiderMember), &respLegacy, candidates, false); err != nil {
		t.Fatalf("attachClaimEphemeralSkills legacy: %v", err)
	} else if n != 0 || len(respLegacy.Agent.Skills) != 0 {
		t.Fatalf("legacy claim attached restricted skill when agent owner lacks access: n=%d skills=%+v", n, respLegacy.Agent.Skills)
	}

	// Resolve endpoint must return 404.
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(restrictedSkill)).Want(http.StatusNotFound)

	// Case 2: Agent owner is senderMember (has access), BUT coalesced task originator is outsiderMember (no access).
	dbfx.Exec(t, `UPDATE agent SET owner_id = $1 WHERE id = $2`, senderMember, agentID)
	dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = $1, accountable_user_id = $1 WHERE id = $2`, outsiderMember, taskID)
	taskRow, err = testHandler.Queries.GetAgentTask(ctx, mustTestUUID(t, taskID))
	if err != nil {
		t.Fatalf("GetAgentTask case 2: %v", err)
	}
	respOrig := AgentTaskResponse{Agent: &TaskAgentData{ID: agentID}}
	if n, err := testHandler.attachClaimEphemeralSkills(ctx, &taskRow, mustTestUUID(t, testWorkspaceID), mustTestUUID(t, senderMember), &respOrig, candidates, true); err != nil {
		t.Fatalf("attachClaimEphemeralSkills originator check: %v", err)
	} else if n != 0 || len(respOrig.Agent.SkillRefs) != 0 {
		t.Fatalf("attached restricted skill when run originator lacks access: n=%d", n)
	}
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(restrictedSkill)).Want(http.StatusNotFound)

	// Case 3: Both sender AND all run principals (owner + originator) have access -> allowed on slim, legacy, and resolve.
	dbfx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = $1, accountable_user_id = $1 WHERE id = $2`, senderMember, taskID)
	taskRow, err = testHandler.Queries.GetAgentTask(ctx, mustTestUUID(t, taskID))
	if err != nil {
		t.Fatalf("GetAgentTask case 3: %v", err)
	}
	respOKSlim := AgentTaskResponse{Agent: &TaskAgentData{ID: agentID}}
	if n, err := testHandler.attachClaimEphemeralSkills(ctx, &taskRow, mustTestUUID(t, testWorkspaceID), mustTestUUID(t, senderMember), &respOKSlim, candidates, true); err != nil {
		t.Fatalf("attachClaimEphemeralSkills allowed slim: %v", err)
	} else if n != 1 || len(respOKSlim.Agent.SkillRefs) != 1 {
		t.Fatalf("expected 1 slim ephemeral skill, got n=%d refs=%+v", n, respOKSlim.Agent.SkillRefs)
	} else if !respOKSlim.Agent.SkillRefs[0].Ephemeral {
		// Unmarked, the daemon would list it in the cached brief (MUL-5377).
		t.Fatal("slim ephemeral skill ref is not marked ephemeral")
	}
	respOKLegacy := AgentTaskResponse{Agent: &TaskAgentData{ID: agentID}}
	if n, err := testHandler.attachClaimEphemeralSkills(ctx, &taskRow, mustTestUUID(t, testWorkspaceID), mustTestUUID(t, senderMember), &respOKLegacy, candidates, false); err != nil {
		t.Fatalf("attachClaimEphemeralSkills allowed legacy: %v", err)
	} else if n != 1 || len(respOKLegacy.Agent.Skills) != 1 {
		t.Fatalf("expected 1 legacy ephemeral skill, got n=%d", n)
	} else if !respOKLegacy.Agent.Skills[0].Ephemeral {
		t.Fatal("legacy ephemeral skill bundle is not marked ephemeral")
	}
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(restrictedSkill)).Want(http.StatusOK)
}

func TestEphemeralSkills_UndeliveredCoalescedAndPostClaimEditsRejected(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	runtimeID := createClaimReclaimRuntime(t, ctx, "eph-boundary-runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "eph-boundary-agent")

	makeSkill := func(name string) string {
		return dbfx.Insert(t, "skill", testutil.Cols{
			"workspace_id": testWorkspaceID,
			"name":         name,
			"description":  "Boundary fixture",
			"content":      name + " content",
			"config":       testutil.Raw("'{}'::jsonb"),
			"created_by":   testUserID,
		})
	}
	skill1 := makeSkill("eph-delivered-1")
	skill2 := makeSkill("eph-undelivered-2")
	skill3 := makeSkill("eph-undelivered-3")
	skillEdited := makeSkill("eph-post-edit-4")

	c1 := dbfx.Insert(t, "comment", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issueID,
		"author_type":  "member",
		"author_id":    testUserID,
		"content":      "Delivered [$eph-delivered-1](slash://skill/" + skill1 + ")",
		"created_at":   testutil.Raw("now() - interval '10 seconds'"),
		"updated_at":   testutil.Raw("now() - interval '10 seconds'"),
	})
	c2 := dbfx.Insert(t, "comment", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issueID,
		"author_type":  "member",
		"author_id":    testUserID,
		"content":      "Undelivered [$eph-undelivered-2](slash://skill/" + skill2 + ")",
		"created_at":   testutil.Raw("now() - interval '8 seconds'"),
		"updated_at":   testutil.Raw("now() - interval '8 seconds'"),
	})
	c3 := dbfx.Insert(t, "comment", testutil.Cols{
		"workspace_id": testWorkspaceID,
		"issue_id":     issueID,
		"author_type":  "member",
		"author_id":    testUserID,
		"content":      "Undelivered [$eph-undelivered-3](slash://skill/" + skill3 + ")",
		"created_at":   testutil.Raw("now() - interval '6 seconds'"),
		"updated_at":   testutil.Raw("now() - interval '6 seconds'"),
	})

	// Three coalesced comments planned, but only c1 was delivered in this claim.
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":            runtimeID,
		"issue_id":              issueID,
		"status":                "dispatched",
		"dispatched_at":         testutil.Raw("now() - interval '5 seconds'"),
		"trigger_comment_id":    c1,
		"coalesced_comment_ids": []string{c2, c3},
		"delivered_comment_ids": []string{c1},
		"originator_user_id":    testUserID,
		"accountable_user_id":   testUserID,
	})

	// Delivered comment's skill resolves 200; undelivered coalesced comments' skills return 404.
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skill1)).Want(http.StatusOK)
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skill2)).Want(http.StatusNotFound)
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skill3)).Want(http.StatusNotFound)

	// Post-claim edit of c1 (updated_at > dispatched_at) must not expand resolve authorization.
	dbfx.Exec(t, `UPDATE comment SET content = $1, updated_at = now() WHERE id = $2`,
		"Edited [$eph-delivered-1](slash://skill/"+skill1+") [$eph-post-edit-4](slash://skill/"+skillEdited+")",
		c1,
	)
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skillEdited)).Want(http.StatusNotFound)
	resolveBundles(t, testHandler, runtimeID, taskID, workspaceRef(skill1)).Want(http.StatusNotFound)
}
