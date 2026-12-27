package handler

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func searchIssuesAs(t *testing.T, userID, q string) []SearchIssueResponse {
	t.Helper()
	req := asUser(newRequest("GET", "/api/issues/search?"+url.Values{"q": {q}}.Encode(), nil), userID)
	var resp struct {
		Issues []SearchIssueResponse `json:"issues"`
	}
	testutil.Call(t, testHandler.SearchIssues, req).Want(http.StatusOK).JSON(&resp)
	return resp.Issues
}

func searchIssueIDs(t *testing.T, q string) []string {
	t.Helper()
	var ids []string
	for _, issue := range searchIssuesAs(t, testUserID, q) {
		ids = append(ids, issue.ID)
	}
	return ids
}

func searchProjectIDs(t *testing.T, userID, q string) []string {
	t.Helper()
	req := asUser(newRequest("GET", "/api/projects/search?"+url.Values{"q": {q}}.Encode(), nil), userID)
	var resp struct {
		Projects []SearchProjectResponse `json:"projects"`
	}
	testutil.Call(t, testHandler.SearchProjects, req).Want(http.StatusOK).JSON(&resp)
	var ids []string
	for _, p := range resp.Projects {
		ids = append(ids, p.ID)
	}
	return ids
}

func TestSearchFoldsVietnameseDiacritics(t *testing.T) {
	accentedTitle := dbfx.Issue(t, "Tìm kiếm khoảnh khắc")
	accentedDesc := dbfx.Issue(t, "plain holder one", testutil.Cols{"description": "Đăng nhập bằng vân tay"})
	accentedComment := dbfx.Issue(t, "plain holder two")
	dbfx.Comment(t, accentedComment, "Sửa lỗi hiển thị hoá đơn")
	plainTitle := dbfx.Issue(t, "Dong bo du lieu nguoi dung")
	decomposed := dbfx.Issue(t, "Chuyẻn đổi tiền tệ")
	project := dbfx.Project(t, "Đường sắt đô thị")

	for q, want := range map[string]string{
		"tim kiem khoanh khac":  accentedTitle,
		"TIM KIEM KHOANH KHAC":  accentedTitle,
		"khac tim":              accentedTitle,
		"dang nhap bang van":    accentedDesc,
		"sua loi hien thi hoa":  accentedComment,
		"đồng bộ dữ liệu người": plainTitle,
		"chuyen doi tien te":    decomposed,
	} {
		if got := searchIssueIDs(t, q); !slices.Contains(got, want) {
			t.Errorf("issue search %q = %v, want %s", q, got, want)
		}
	}
	for _, q := range []string{"duong sat do thi", "đường sắt đô thị", "do thi duong"} {
		if got := searchProjectIDs(t, testUserID, q); !slices.Contains(got, project) {
			t.Errorf("project search %q = %v, want %s", q, got, project)
		}
	}

	for _, issue := range searchIssuesAs(t, testUserID, "dang nhap bang van") {
		if issue.ID == accentedDesc && (issue.MatchedDescriptionSnippet == nil || issue.MatchSource != "description") {
			t.Errorf("folded description match: source=%q snippet=%v", issue.MatchSource, issue.MatchedDescriptionSnippet)
		}
	}
	long := strings.Repeat("mở đầu ", 60) + "Đăng nhập ở cuối"
	if got := extractSnippet(long, "dang nhap"); !strings.Contains(got, "Đăng nhập") {
		t.Errorf("snippet %q is not centred on the folded match", got)
	}
}

func TestSearchFoldingKeepsScoping(t *testing.T) {
	f := newPrivateProjectFixture(t)
	const secret = "Bí mật lương thưởng cuối năm"
	hidden := dbfx.Issue(t, secret, testutil.Cols{"project_id": f.projectID})

	other := dbfx.Workspace(t, "Other folded search", "other-folded-"+f.marker)
	foreign := dbfx.Issue(t, secret, testutil.Cols{"workspace_id": other})
	dbfx.Comment(t, foreign, secret, testutil.Cols{"workspace_id": other})
	foreignProject := dbfx.Project(t, secret, testutil.Cols{"workspace_id": other})

	// Folded matches retain access boundaries.
	for _, q := range []string{"bi mat luong thuong"} {
		var got []string
		for _, issue := range searchIssuesAs(t, f.insider, q) {
			got = append(got, issue.ID)
		}
		if !slices.Contains(got, hidden) || slices.Contains(got, foreign) {
			t.Errorf("insider %q = %v, want %s and not %s", q, got, hidden, foreign)
		}
		if got := searchIssuesAs(t, f.outsider, q); len(got) != 0 {
			t.Errorf("outsider %q exposed %+v", q, got)
		}
		if got := searchProjectIDs(t, testUserID, q); slices.Contains(got, foreignProject) {
			t.Errorf("project search %q crossed workspaces: %v", q, got)
		}
	}
}

func TestSearchFoldedWildcardsStayLiteral(t *testing.T) {
	wanted := dbfx.Issue(t, "Budget 100％ approved")
	unrelated := dbfx.Issue(t, "Budget 1000 approved")
	got := searchIssueIDs(t, "100％")
	if !slices.Contains(got, wanted) || slices.Contains(got, unrelated) {
		t.Fatalf("folded percent became a wildcard: %v", got)
	}
	french := dbfx.Issue(t, "Réparer la connexion")
	if got := searchIssueIDs(t, "reparer"); !slices.Contains(got, french) {
		t.Fatalf("French diacritic search missed issue: %v", got)
	}
}

func TestFoldTextStrokeLetters(t *testing.T) {
	for _, text := range []string{"Łódź Ørsted", "łódź ørsted", "ŁÓDŹ ØRSTED"} {
		if got := foldText(text); got != "lodz orsted" {
			t.Errorf("foldText(%q) = %q, want lodz orsted", text, got)
		}
	}
}

func TestSearchStrokeLettersSnippet(t *testing.T) {
	title := dbfx.Issue(t, "Łódź Ørsted")
	if got := searchIssueIDs(t, "lodz orsted"); !slices.Contains(got, title) {
		t.Fatalf("stroke-letter search missed issue: %v", got)
	}
	text := strings.Repeat("prefix ", 60) + "Łódź Ørsted"
	if got := extractSnippet(text, "lodz orsted"); !strings.Contains(got, "Łódź Ørsted") {
		t.Fatalf("snippet missed stroke-letter match: %q", got)
	}
}
