package knovia

import (
	"strings"
	"testing"
)

func TestResolveRecentPages(t *testing.T) {
	f := setupFixture(t)
	user := f.addAccountTestMember()
	f.allowDefaultPages(user, "view")
	first := f.page(1, 0, "first page")
	second := f.page(1, 0, "second page")
	excluded := f.page(1, 0, "deleted title")
	f.request(f.admin, "PATCH", excluded.api(), 200, map[string]bool{"deleted": true}, nil)
	const path = "/api/recent-pages/resolve"
	query := map[string]any{"user": user, "ids": []int64{second.ID, first.ID, second.ID, excluded.ID, 987654321}}
	var got []struct {
		ID        int64
		Space     int64
		SpaceName string
		Title     string
	}
	data := f.request(f.member, "POST", path, 200, query, &got)
	if len(got) != 2 || got[0].ID != second.ID || got[1].ID != first.ID || got[0].SpaceName == "" || got[1].Space != 1 || strings.Contains(string(data), "deleted title") {
		t.Fatalf("invalid recent pages %s", data)
	}
	f.request(f.admin, "PUT", second.api()+"/permissions", 200, map[string]string{"defaultRole": "none"}, nil)
	data = f.request(f.member, "POST", path, 200, query, &got)
	if len(got) != 1 || got[0].Title != "first page" || strings.Contains(string(data), "second page") {
		t.Fatalf("revoked entry exposed %s", data)
	}
	f.request(f.admin, "POST", path, 400, query, nil)
	query["ids"] = make([]int64, 51)
	f.request(f.member, "POST", path, 400, query, nil)
	query["ids"] = []int64{0}
	f.request(f.member, "POST", path, 400, query, nil)
}
