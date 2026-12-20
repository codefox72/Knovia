package knovia

import "testing"

func TestPageVerificationAccessRefreshScope(t *testing.T) {
	for _, action := range []string{"apply", "withdraw", "invite", "decline", "approve", "remove", "permission"} {
		t.Run(action, func(t *testing.T) {
			f := setupFixture(t)
			f.app.stopHistory()
			<-f.app.verificationDone
			space := permissionScenarioSpace(f, "edit")
			f.updateAccess(space.ID, map[string]any{"action": "profile", "visibility": "approval"})
			applicant := addPermissionAccount(f, "applicant", 0)
			other := addPermissionAccount(f, "other", space.ID)
			unrelated := f.page(space.ID, 0, "其他成员的计划")
			parent := f.page(space.ID, 0, "父页面")
			child := f.page(space.ID, parent.ID, "子页面")
			path := participationURL(space.ID)
			settings := settingsURL(space.ID)
			admin := func(action string, request int64) {
				t.Helper()
				f.request(f.admin, "POST", settings, 200, map[string]any{"action": action, "user": applicant.id, "request": request}, nil)
			}
			member := func(action string, request int64) {
				t.Helper()
				f.request(applicant.client, "POST", path, 200, map[string]any{"action": action, "request": request}, nil)
			}
			var req int64
			switch action {
			case "withdraw", "approve":
				member("apply", 0)
			case "decline":
				admin("invite", 0)
			case "remove", "permission":
				f.addSpaceMember(space.ID, applicant.id)
				f.handoverPlan(child, applicant.id)
			}
			if action == "withdraw" || action == "approve" || action == "decline" {
				if err := f.app.db.QueryRow("SELECT id FROM space_requests WHERE space_id=? AND user_id=?", space.ID, applicant.id).Scan(&req); err != nil {
					t.Fatal(err)
				}
			}
			f.handoverPlan(unrelated, other.id)
			// A plan outside the affected member or subtree must not have its
			// reminder recalculated as a side effect of this request.
			if _, err := f.app.db.Exec("UPDATE page_owners SET remind_at=123 WHERE page_id=?", unrelated.ID); err != nil {
				t.Fatal(err)
			}
			switch action {
			case "apply", "withdraw", "decline":
				member(action, req)
			case "permission":
				setPermissionRows(f, parent, "none")
			default:
				admin(action, req)
			}
			if action == "remove" || action == "permission" {
				f.verificationNotices(f.admin, child, "handover")
				f.verificationNotices(applicant.client, child, "")
			}
			var remind int64
			if err := f.app.db.QueryRow("SELECT remind_at FROM page_owners WHERE page_id=?", unrelated.ID).Scan(&remind); err != nil || remind != 123 {
				t.Fatalf("unrelated plan recalculated: %d %v", remind, err)
			}
		})
	}
}

func TestPageVerificationManagerChangeRefreshesOtherOwners(t *testing.T) {
	f := setupFixture(t)
	manager := addPermissionAccount(f, "manager", 0)
	owner := addPermissionAccount(f, "owner", 0)
	var space Space
	f.request(manager.client, "POST", "/api/spaces", 201, Space{Name: "冻结与恢复", DefaultRole: "edit", Visibility: "open"}, &space)
	f.request(owner.client, "POST", participationURL(space.ID), 200, map[string]string{"action": "join"}, nil)
	p := shareTestPage(f, manager.client, space.ID, 0, "其他成员的计划")
	f.request(manager.client, "PUT", p.api()+"/verification", 200, map[string]any{"userId": manager.id, "ownerId": owner.id, "action": "assign", "revision": 0, "days": 30}, nil)
	f.request(owner.client, "PUT", p.api()+"/verification", 200, map[string]any{"userId": owner.id, "action": "confirm", "revision": 1, "current": 0}, nil)
	before := f.verificationAs(owner.client, p, "valid")
	for _, suspended := range []bool{true, false} {
		f.request(f.admin, "POST", "/api/admin", 200, map[string]any{"action": "status", "user": manager.id, "suspended": suspended}, nil)
		want := before.DueAt - verificationWarning
		if suspended {
			want = 0
		}
		var remind int64
		if err := f.app.db.QueryRow("SELECT remind_at FROM page_owners WHERE page_id=?", p.ID).Scan(&remind); err != nil || remind != want {
			t.Fatalf("suspended %v, want %d, got %d (%v)", suspended, want, remind, err)
		}
	}
}
