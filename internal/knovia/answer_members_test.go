package knovia

import (
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

const memberLimitsPath = "/api/spaces/1/answers/members"
const myAnswersPath = "/api/account/answers/limits"

func TestAnswerMemberPolicyAndAttribution(t *testing.T) {
	f := setupFixture(t)
	m := addPermissionAccount(f, "reader", 1)
	outsider := addPermissionAccount(f, "outside", 0)
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy at noon.")
	withExternal(f, 0, func(w http.ResponseWriter, p answerPrompt) {
		fmt.Fprint(w, `{"usage":{"total_tokens":12},"choices":[{"message":{"content":"{\"status\":\"answer\",\"ids\":[1]}"}}]}`)
	})
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	const reportPath = localEndpoint + "?view=members&sort=tokens&dir=desc"
	var report struct {
		AI struct {
			Revision       string
			Default, Space answerLimit
		}
		Members []struct {
			ID int64
			AI answerLimit
		}
	}
	read := func() string {
		f.request(f.admin, "GET", reportPath, 200, nil, &report)
		if report.AI.Revision == "" {
			t.Fatal("missing member policy revision")
		}
		return report.AI.Revision
	}
	original := read()
	body := func(id int64, mode string, calls, tokens int) map[string]any {
		return map[string]any{"user": id, "mode": mode, "calls": calls, "tokens": tokens, "revision": report.AI.Revision}
	}
	set := func(id int64, mode string, calls, tokens int) {
		f.request(f.admin, "PUT", memberLimitsPath, 200, body(id, mode, calls, tokens), nil)
		read()
	}
	f.request(m.client, "GET", reportPath, 404, nil, nil)
	f.request(m.client, "PUT", memberLimitsPath, 404, body(m.id, "limit", 1, 1), nil)
	f.request(f.admin, "PUT", memberLimitsPath, 404, body(outsider.id, "disabled", 0, 0), nil)
	f.request(f.admin, "PUT", memberLimitsPath, 400, body(0, "inherit", 0, 0), nil)
	f.request(f.admin, "PUT", memberLimitsPath, 400, body(1, "limit", -1, 0), nil)
	set(0, "limit", 2, 100)
	stale := body(1, "limit", 3, 0)
	stale["revision"] = original
	f.request(f.admin, "PUT", memberLimitsPath, 409, stale, nil)
	ask := func(want string) {
		p := previewExternal(f, f.admin, 1, 0, false)
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": p.Disclosure}, &out)
		if out.Status != want {
			t.Fatalf("got %s want %s", out.Status, want)
		}
	}
	ask("answer")
	set(1, "limit", 5, 12)
	ask("memberBudget")
	set(1, "inherit", 0, 0)
	ask("answer")
	ask("memberBudget")
	set(1, "disabled", 0, 0)
	ask("memberDisabled")
	set(1, "unlimited", 0, 0)
	ask("answer")
	read()
	if report.Members[0].ID != 1 || report.Members[0].AI.UsedCalls != 3 || report.Members[0].AI.UsedTokens != 36 || report.Members[0].AI.Inherited || report.AI.Space.UsedCalls != 3 || report.AI.Space.UsedTokens != 36 {
		t.Fatal(report)
	}
	var mine struct{ Spaces []answerLimit }
	f.request(m.client, "GET", myAnswersPath+"?user=1", 200, nil, &mine)
	if len(mine.Spaces) != 1 || mine.Spaces[0].UsedCalls != 0 || mine.Spaces[0].Calls != 2 || !mine.Spaces[0].Inherited {
		t.Fatal(mine)
	}
	f.request(outsider.client, "GET", myAnswersPath, 200, nil, &mine)
	if len(mine.Spaces) != 0 {
		t.Fatal(mine)
	}
	f.request(f.admin, "GET", localEndpoint+"?view=members&sort=calls&dir=asc", 200, nil, &report)
	if report.Members[len(report.Members)-1].ID != 1 {
		t.Fatal(report)
	}
	set(1, "limit", 4, 10)
	if _, err := f.app.db.Exec("UPDATE answer_model_state SET supports_tokens=0"); err != nil {
		t.Fatal(err)
	}
	read()
	f.request(f.admin, "PUT", memberLimitsPath, 400, body(1, "limit", 4, 12), nil)
	f.request(f.admin, "PUT", memberLimitsPath, 200, map[string]any{"user": 1, "mode": "limit", "calls": 4, "revision": report.AI.Revision}, nil)
	ask("answer")
	ask("memberBudget")
	read()
	if report.Members[0].AI.Tokens != 10 {
		t.Fatal("dormant token limit lost")
	}
}

func TestAnswerMemberCrossSpaceAndRejoin(t *testing.T) {
	f := setupFixture(t)
	other := permissionScenarioSpace(f, "view")
	manager := addPermissionAccount(f, "manager", 0)
	f.inviteManager(1, manager)
	m := addPermissionAccount(f, "reader", 1)
	f.addSpaceMember(other.ID, m.id)
	f.allowDefaultPages(m.id, "view")
	answerPage(f, f.page(1, 0, "Deploy A"), "Deploy application one.")
	answerPage(f, f.page(other.ID, 0, "Deploy B"), "Deploy application two.")
	withLocalAnswers(f, func(p answerPrompt) string {
		if len(p.Sources) != 1 || p.Sources[0].Title != "Deploy B" {
			t.Errorf("excluded space leaked: %+v", p)
		}
		return `{"status":"answer","ids":[1]}`
	})
	var d localReport
	f.request(manager.client, "GET", localEndpoint+"?view=members", 200, nil, &d)
	if d.AI == nil {
		t.Fatal("missing settings")
	}
	body := map[string]any{"revision": d.AI.Revision, "user": m.id, "mode": "disabled"}
	f.request(manager.client, "PUT", memberLimitsPath, 200, body, nil)
	f.request(manager.client, "PUT", fmt.Sprintf("/api/spaces/%d/answers/members", other.ID), 404, body, nil)
	ask := func(space int64, want string) {
		var out answerOutput
		f.request(m.client, "POST", askEndpoint, 200, map[string]any{"user": m.id, "space": space, "question": "Deploy"}, &out)
		if out.Status != want {
			t.Fatalf("scope %d got %+v want %s", space, out, want)
		}
	}
	ask(1, "memberDisabled")
	ask(0, "answer")
	var mine struct{ Spaces []answerLimit }
	f.request(m.client, "GET", myAnswersPath, 200, nil, &mine)
	if len(mine.Spaces) != 2 {
		t.Fatal(mine)
	}
	for _, v := range mine.Spaces {
		if (v.Space == 1 && v.UsedCalls != 0) || (v.Space == other.ID && v.UsedCalls != 1) {
			t.Fatal(mine)
		}
	}
	if _, err := f.app.db.Exec("DELETE FROM space_memberships WHERE space_id=1 AND user_id=?", m.id); err != nil {
		t.Fatal(err)
	}
	f.request(m.client, "GET", myAnswersPath, 200, nil, &mine)
	if len(mine.Spaces) != 1 || mine.Spaces[0].Space != other.ID {
		t.Fatal(mine)
	}
	f.addSpaceMember(1, m.id)
	ask(1, "memberDisabled")
	f.assertOperationRows("audit_events WHERE action='answers.memberLimits' AND space_id=1 AND object_type='user'", 1)
}

func TestAnswerMemberAtomicReservation(t *testing.T) {
	f := setupFixture(t)
	other := permissionScenarioSpace(f, "view")
	withLocalAnswers(f, func(p answerPrompt) string { t.Error("no model call expected"); return "" })
	if _, err := f.app.db.Exec("INSERT INTO answer_member_defaults(space_id,calls,revision) VALUES(1,1,'test')"); err != nil {
		t.Fatal(err)
	}
	reserve := func(ids ...int64) error {
		tx, err := f.app.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		day := time.Now().UTC().Format(time.DateOnly)
		if err = reserveSpaceCalls(tx, day, 1, ids); err != nil {
			return err
		}
		return tx.Commit()
	}
	ch := make(chan error, 6)
	for range 6 {
		go func() { ch <- reserve(1) }()
	}
	done := 0
	for range 6 {
		if err := <-ch; err == nil {
			done++
		} else if !errors.Is(err, errMemberBudget) {
			t.Fatal(err)
		}
	}
	if done != 1 {
		t.Fatalf("%d reservations", done)
	}
	if err := reserve(other.ID, 1); !errors.Is(err, errMemberBudget) {
		t.Fatal(err)
	}
	f.assertOperationRows("answer_member_usage WHERE calls=1 AND user_id=1 AND space_id=1", 1)
	f.assertOperationRows("answer_space_usage WHERE calls=1 AND space_id=1", 1)
	f.assertOperationRows("answer_member_usage WHERE space_id<>1", 0)
	f.assertOperationRows("answer_space_usage WHERE space_id<>1", 0)
	if _, err := f.app.db.Exec("UPDATE answer_member_usage SET day='2000-01-01';UPDATE answer_space_usage SET day='2000-01-01'"); err != nil {
		t.Fatal(err)
	}
	if err := reserve(1); err != nil {
		t.Fatal(err)
	}
}

func TestAnswerMemberWorkspaceBudgetRollback(t *testing.T) {
	f := setupFixture(t)
	answerPage(f, f.page(1, 0, "Deploy"), "Deploy at noon.")
	withExternal(f, 1, func(w http.ResponseWriter, p answerPrompt) { externalReply(w) })
	changeExternal(f, 0, true)
	changeExternal(f, 1, true)
	p := previewExternal(f, f.admin, 1, 0, false)
	for _, want := range []string{"answer", "budget"} {
		var out answerOutput
		f.request(f.admin, "POST", askEndpoint, 200, map[string]any{"user": 1, "space": 1, "question": "Deploy", "disclosure": p.Disclosure}, &out)
		if out.Status != want {
			t.Fatalf("got %s want %s", out.Status, want)
		}
	}
	f.assertOperationRows("answer_member_usage WHERE calls=1 AND reported=0 AND tokens=0", 1)
	f.assertOperationRows("answer_space_usage WHERE calls=1 AND reported=0 AND tokens=0", 1)
}

func TestAnswerMemberSortingBeforePagination(t *testing.T) {
	f := setupFixture(t)
	withLocalAnswers(f, func(p answerPrompt) string { t.Error("unexpected request"); return "" })
	for i := 1; i <= 22; i++ {
		var id int64
		if err := f.app.db.QueryRow("INSERT INTO users(email,name,password) SELECT ?,?,password FROM users WHERE id=1 RETURNING id", fmt.Sprintf("member%d@example.test", i), fmt.Sprintf("Member %02d", i)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		f.addSpaceMember(1, id)
		if _, err := f.app.db.Exec("INSERT INTO answer_member_usage (day,space_id,user_id,calls,tokens,reported) VALUES(date('now'),1,?,?,?,?)", id, i, 100-i, i); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query, first string
		count        int
		more         bool
	}{
		{"q=member&sort=calls&dir=desc", "Member 22", 20, true},
		{"q=member&sort=calls&dir=desc&offset=20", "Member 02", 2, false},
		{"q=member&sort=tokens&dir=desc", "Member 01", 20, true},
		{"sort=calls&dir=asc&q=member+2", "Member 20", 3, false},
	} {
		var d localReport
		f.request(f.admin, "GET", localEndpoint+"?view=members&"+tc.query, 200, nil, &d)
		if len(d.Members) != tc.count || d.More != tc.more || d.Members[0].Name != tc.first {
			t.Fatal(tc, d)
		}
	}
}
