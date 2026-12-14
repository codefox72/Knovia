package knovia

import (
	"net/netip"
	"net/url"
	"strings"
	"testing"
)

func TestAccountReadingPreferences(t *testing.T) {
	f := setupFixture(t)
	path := "/api/account/preferences"
	settings := map[string]any{"theme": "dark", "outline": true, "linkPreviews": true}
	var got map[string]any
	f.request(f.admin, "PUT", path, 200, settings, &got)
	if got["outline"] != true || got["linkPreviews"] != true {
		t.Fatalf("reading preferences: %v", got)
	}
	delete(settings, "outline")
	delete(settings, "linkPreviews")
	f.request(f.admin, "PUT", path, 200, settings, nil)
	f.request(f.admin, "GET", path, 200, nil, &got)
	if got["outline"] != true || got["linkPreviews"] != true {
		t.Fatalf("older client cleared preferences: %v", got)
	}
	settings["linkPreviews"] = false
	f.request(f.admin, "PUT", path, 200, settings, nil)
	f.request(f.admin, "GET", "/api/link-preview?url=https%3A%2F%2Fexample.org", 403, nil, nil)
}

func TestWebsitePreviewMetadata(t *testing.T) {
	origin, _ := url.Parse("https://example.org/docs/page")
	card, err := readPreviewMetadata(strings.NewReader(`<html><head><title>fallback</title><meta property="og:title" content="A &amp; B"><meta name="description" content="Details"><meta property="og:image" content="../cover.jpg"></head><body>irrelevant</body></html>`), origin)
	if err != nil || card.Title != "A & B" || card.Description != "Details" || card.Image != "https://example.org/cover.jpg" {
		t.Fatalf("metadata %#v, %v", card, err)
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "100.64.0.1", "169.254.1.2", "::ffff:192.168.1.1", "2001:db8::1", "64:ff9b::7f00:1"} {
		if previewAddressAllowed(netip.MustParseAddr(ip)) {
			t.Errorf("accepted non-public address %s", ip)
		}
	}
	if !previewAddressAllowed(netip.MustParseAddr("1.1.1.1")) {
		t.Error("public address excluded")
	}
}
