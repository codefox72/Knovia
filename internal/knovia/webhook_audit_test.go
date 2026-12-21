package knovia

import (
	"strings"
	"testing"
)

func deliveryAudit(f *fixture, space, actor int64, action, result, status string) string {
	f.t.Helper()
	kind, id := "workspace", int64(1)
	if space != 0 {
		kind, id = "space", space
	}
	attempt := operationEvent(f, space, actor, id, kind, action, "attempted")
	outcome := operationEvent(f, space, actor, id, kind, action, result)
	if attempt.EventID == outcome.EventID || attempt.RequestID != outcome.RequestID || attempt.BatchID == "" || attempt.BatchID != outcome.BatchID || !strings.Contains(outcome.Fields, "status:"+status) {
		f.t.Errorf("unpaired %s audit: %+v %+v", action, attempt, outcome)
	}
	if actor == 0 && (attempt.Source != "server" || outcome.Source != "server") {
		f.t.Errorf("wrong delivery origin: %+v", outcome)
	}
	return outcome.BatchID
}

func TestGroupHookDeliveryAudit(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "Private title")
	if err := f.app.deliverGroup(t.Context(), "alpha"); err != nil {
		t.Fatal(err)
	}
	f.take()
	f.status.Store(403)
	f.post(groupSpace, "alpha", 502, map[string]any{"action": "test"})
	f.take()
	f.post(groupSpace, "alpha", 200, map[string]any{"action": "delete"})
	f.count("group_delivery_log WHERE space_id=1", 0)
	f.count("group_outbox", 0)
	id := deliveryAudit(f.fixture, 0, 1, "groupHook.test", "success", "sent")
	if deliveryAudit(f.fixture, 1, 1, "groupHook.test", "failed", "connection") != id || deliveryAudit(f.fixture, 1, 0, "groupHook.delivery", "success", "sent") != id {
		t.Error("changed connection identity after subscription deletion")
	}
	f.post(groupAdmin, "beta", 502, map[string]any{"action": "test"})
	f.take()
	if operationEvent(f.fixture, 0, 1, 1, "workspace", "groupHook.test", "failed").BatchID == id {
		t.Error("distinct connections share identity")
	}
	checkAuditRedaction(f.fixture, "alpha", "beta", "private-alpha", "127.0.", "Private title", groupSecret, "secret diagnostic")
}

func TestMattermostDeliveryAudit(t *testing.T) {
	f := mmSetup(t)
	f.authorize()
	f.enable(f.member, "@alice")
	f.exec("INSERT INTO activity_alerts(user_id,kind) VALUES(2,'personalQuota')")
	f.response.Store(400)
	f.deliver()
	f.message("@alice")
	f.count("mattermost_outbox", 0)
	f.exec("DELETE FROM mattermost_bindings; DELETE FROM mattermost_throttle")
	f.configure()
	f.request(f.admin, "POST", mmAdminPath+"/hq", 502, map[string]any{"action": "test", "username": "@admin.test", "revision": f.revision()}, nil)
	f.message("@admin.test")
	id := deliveryAudit(f.fixture, 0, 2, "mattermost.test", "success", "sent")
	if deliveryAudit(f.fixture, 0, 0, "mattermost.delivery", "failed", "recipient") != id || operationEvent(f.fixture, 0, 1, 1, "workspace", "mattermost.test", "failed").BatchID != id {
		t.Error("connection identity changed")
	}
	checkAuditRedaction(f.fixture, "alice", "admin.test", "privatehq", "127.0.", "private diagnostic", "personalQuota")
}

func TestDeliveryAuditPrecedesDispatch(t *testing.T) {
	f := groupSetup(t)
	f.subscribe("alpha", "en")
	f.page(1, 0, "queued")
	f.exec("CREATE TRIGGER no_audit BEFORE INSERT ON audit_events BEGIN SELECT raise(ABORT,'no audit'); END")
	f.post(groupSpace, "alpha", 500, map[string]any{"action": "test"})
	if err := f.app.deliverGroup(t.Context(), "alpha"); err == nil || len(f.sent) > 0 {
		t.Error("sent without a dispatch audit")
	}
	f.count("group_outbox WHERE attempts=0", 1)
}
