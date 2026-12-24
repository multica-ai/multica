package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// RunMayRead answers in one statement what projectaccess.ForPrincipals answers
// for every other reader. The two must agree for each kind of person and
// project, or a run could be started that is never delivered.
func TestRunMayReadAgreesWithForPrincipals(t *testing.T) {
	ctx := context.Background()
	f, owner := newPrincipalFixture(t)
	guest, member, inBoth, gone := f.member(t, "read-guest"), f.member(t, "read-member"), f.member(t, "read-both"), f.member(t, "read-gone")
	f.Exec(t, "UPDATE member SET role='guest' WHERE workspace_id=$1 AND user_id=$2", f.WorkspaceID, guest)
	f.Exec(t, "DELETE FROM member WHERE workspace_id=$1 AND user_id=$2", f.WorkspaceID, gone)
	open := f.Project(t, "read open")
	private := f.Project(t, "read private", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	for _, row := range [][2]string{{open, guest}, {open, inBoth}, {private, guest}, {private, inBoth}} {
		f.InsertNoID(t, "project_member", testutil.Cols{
			"workspace_id": f.WorkspaceID, "project_id": row[0], "user_id": row[1],
		}, "project_id = $1 AND user_id = $2", row[0], row[1])
	}
	otherOpen := f.Project(t, "read other open")

	id := func(s string) pgtype.UUID {
		if s == "" {
			return pgtype.UUID{}
		}
		return parseTestUUID(t, s)
	}
	people := map[string][]string{
		"nobody": nil, "owner": {owner}, "member": {member}, "guest": {guest}, "former member": {gone},
		"in both projects": {inBoth}, "guest and member in both": {guest, inBoth},
		"guest and owner": {guest, owner}, "member in both and owner": {inBoth, owner}, "same person twice": {inBoth, inBoth},
	}
	places := map[string]string{"open": open, "other open": otherOpen, "private": private, "no project": ""}
	for who, users := range people {
		principals := make([]pgtype.UUID, 0, len(users)+1)
		for _, u := range users {
			principals = append(principals, id(u))
		}
		principals = append(principals, pgtype.UUID{}) // an unset person is ignored
		hidden, err := projectaccess.ForPrincipals(ctx, f.q, id(f.WorkspaceID), principals...)
		if err != nil {
			t.Fatal(err)
		}
		for where, project := range places {
			cols := testutil.Cols{}
			if project != "" {
				cols["project_id"] = project
			}
			want := hidden.CanSeeProject(id(project))
			for how, reads := range map[string]projectaccess.RunReads{
				"project": {ProjectIDs: []pgtype.UUID{id(project)}},
				"issue":   {IssueIDs: []pgtype.UUID{id(f.Issue(t, "read "+where, cols))}},
			} {
				got, err := projectaccess.RunMayRead(ctx, f.q, id(f.WorkspaceID), reads, principals...)
				if err != nil {
					t.Fatal(err)
				}
				if got != want {
					t.Errorf("%s reading %s by %s = %v, want %v", who, where, how, got, want)
				}
			}
		}
	}
}

// swapBeforeQuery runs swap just before the nth query it is asked for.
type swapBeforeQuery struct {
	*pgxpool.Pool
	nth, seen int
	swap      func()
}

func (d *swapBeforeQuery) step() {
	if d.seen++; d.seen == d.nth {
		d.swap()
	}
}

func (d *swapBeforeQuery) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	d.step()
	return d.Pool.QueryRow(ctx, sql, args...)
}

func (d *swapBeforeQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.step()
	return d.Pool.Query(ctx, sql, args...)
}

// One of the run's two people is removed and the other added while the check
// is reading. They never have access together, so it may not pass wherever the
// swap lands. A check split over several reads sees each person while they
// are in.
func TestRunMayReadNeverPassesAcrossAMembershipSwap(t *testing.T) {
	ctx := context.Background()
	f, owner := newPrincipalFixture(t)
	member := f.member(t, "swap")
	pool := newResolveOriginatorPool(t)
	for _, people := range [][2]string{{member, owner}, {owner, member}} {
		for nth := 1; ; nth++ {
			project := f.Project(t, "swap project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
			issue := f.Issue(t, "swap issue", testutil.Cols{"project_id": project})
			add := func(userID string) {
				f.InsertNoID(t, "project_member", testutil.Cols{
					"workspace_id": f.WorkspaceID, "project_id": project, "user_id": userID,
				}, "project_id = $1 AND user_id = $2", project, userID)
			}
			add(people[0])
			reader := &swapBeforeQuery{Pool: pool, nth: nth, swap: func() {
				f.Exec(t, "DELETE FROM project_member WHERE project_id=$1 AND user_id=$2", project, people[0])
				add(people[1])
			}}
			allowed, err := projectaccess.RunMayRead(ctx, db.New(reader), parseTestUUID(t, f.WorkspaceID),
				projectaccess.RunReads{IssueIDs: []pgtype.UUID{parseTestUUID(t, issue)}}, parseTestUUID(t, member), parseTestUUID(t, owner))
			if err != nil {
				t.Fatal(err)
			}
			if allowed {
				t.Fatalf("passed with the swap before read %d, though the two were never in together", nth)
			}
			if reader.seen < nth {
				break // the swap came after the last read
			}
		}
	}
}

// Enqueue applies the guest rule too, so a run that delivery would always
// cancel is refused where it is asked for.
func TestEnqueueRefusesWhatAGuestCannotSee(t *testing.T) {
	ctx := context.Background()
	f, _ := newPrincipalFixture(t)
	guest := f.member(t, "enqueue-guest")
	f.Exec(t, "UPDATE member SET role='guest' WHERE workspace_id=$1 AND user_id=$2", f.WorkspaceID, guest)
	open := f.Project(t, "enqueue open")
	agent, err := f.q.GetAgent(ctx, parseTestUUID(t, f.privateAgentOwnedBy(t, f.UserID, "enqueue-guest")))
	if err != nil {
		t.Fatal(err)
	}
	check := func(projectID string) error {
		cols := testutil.Cols{}
		if projectID != "" {
			cols["project_id"] = projectID
		}
		issue, err := f.q.GetIssue(ctx, parseTestUUID(t, f.Issue(t, "enqueue issue", cols)))
		if err != nil {
			t.Fatal(err)
		}
		return f.svc.TaskSvc.guardRunProjectAccess(ctx, issue, agent, parseTestUUID(t, guest), pgtype.UUID{})
	}
	for name, project := range map[string]string{"another project": open, "no project": ""} {
		if err := check(project); err != ErrProjectAccessDenied {
			t.Errorf("guest's run in %s: err = %v, want ErrProjectAccessDenied", name, err)
		}
	}
	f.InsertNoID(t, "project_member", testutil.Cols{
		"workspace_id": f.WorkspaceID, "project_id": open, "user_id": guest,
	}, "project_id = $1 AND user_id = $2", open, guest)
	if err := check(open); err != nil {
		t.Errorf("guest's run in its own project: %v", err)
	}
}

// The sub-issue rule acts for the parent's creator. Once they are a guest who
// cannot see the parent, nobody is woken and the timeline says why.
func TestChildDoneWakeupRecordsAGuestCreatorAsBlocked(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name          string
		demote, share bool
		wantRuns      int
	}{
		{"creator is a member", false, false, 1},
		{"creator became a guest outside the project", true, false, 0},
		{"creator became a guest of the project", true, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPrivateRunFixture(t, false)
			s := &IssueWakeupService{Tasks: f.svc.TaskSvc}
			open := f.Project(t, "pp-run open project")
			creator := f.principalFixture.member(t, "pp-run-creator")
			f.Exec(t, "UPDATE issue SET status='in_progress',project_id=$4,assignee_type='agent',assignee_id=$2,creator_id=$3 WHERE id=$1", f.issue, f.agent, creator, open)
			child := f.Issue(t, "pp-run child", testutil.Cols{"parent_issue_id": f.issue, "project_id": open, "status": "in_progress"})
			f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", f.issue)
			f.Exec(t, "INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1,'workspace',$2)", f.agent, f.WorkspaceID)
			f.Cleanup(t, "DELETE FROM agent_invocation_target WHERE agent_id=$1", f.agent)
			f.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
			if err := s.ProcessChildEvents(ctx, f.issue); err != nil {
				t.Fatal(err)
			}
			if tc.demote {
				f.Exec(t, "UPDATE member SET role='guest' WHERE workspace_id=$1 AND user_id=$2", f.WorkspaceID, creator)
			}
			if tc.share {
				f.InsertNoID(t, "project_member", testutil.Cols{
					"workspace_id": f.WorkspaceID, "project_id": open, "user_id": creator,
				}, "project_id = $1 AND user_id = $2", open, creator)
			}
			f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", child)
			if err := s.ProcessChildEvents(ctx, f.issue); err != nil {
				t.Fatal(err)
			}
			if n := f.issueRuns(t); n != tc.wantRuns {
				t.Fatalf("runs on the parent = %d, want %d", n, tc.wantRuns)
			}
			blocked := f.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id=$1
				AND details->>'outcome'='none' AND details->>'reason'='project_access_blocked'`, f.issue)
			if want := 1 - tc.wantRuns; blocked != want {
				t.Fatalf("blocked timeline entries = %d, want %d", blocked, want)
			}
		})
	}
}
