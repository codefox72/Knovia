package knovia

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

type websiteCard struct {
	Title       string `json:"title"`
	Description string `json:"description,omitempty"`
	Image       string `json:"image,omitempty"`
	Site        string `json:"site"`
}

var noWebsitePreview = problem{422, "此网站暂无预览"}
var previewSlots = make(chan struct{}, 8)
var previewWaiters = make(chan struct{}, 24)
var excludedPreviewRanges = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}
var publicIPv6 = netip.MustParsePrefix("2000::/3")

func previewAddressAllowed(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Is6() && !publicIPv6.Contains(ip) {
		return false
	}
	for _, prefix := range excludedPreviewRanges {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}

func validPreviewURL(u *url.URL) bool {
	return u != nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil &&
		(u.Port() == "" || u.Port() == "80" || u.Port() == "443")
}

// Connect to the exact vetted address. Redirects undergo the same checks.
func dialPreview(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		if !previewAddressAllowed(ip) {
			return nil, noWebsitePreview
		}
	}
	dialer := net.Dialer{Timeout: 3 * time.Second}
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
	}
	return nil, noWebsitePreview
}

var previewClient = &http.Client{
	Timeout:   6 * time.Second,
	Transport: &http.Transport{DialContext: dialPreview, IdleConnTimeout: 30 * time.Second, MaxIdleConns: 8, MaxResponseHeaderBytes: 64 << 10},
	CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 || !validPreviewURL(r.URL) {
			return noWebsitePreview
		}
		r.Header.Del("Referer")
		return nil
	},
}

func (s *Server) withPreview(r *http.Request, user User, consume func(*http.Response) error) error {
	var enabled bool
	err := s.db.QueryRowContext(r.Context(), "SELECT EXISTS(SELECT 1 FROM account_reading_preferences WHERE user_id=? AND link_previews=1)", user.ID).Scan(&enabled)
	if err != nil {
		return err
	}
	if !enabled {
		return problem{403, "网站预览已关闭"}
	}
	raw := r.URL.Query().Get("url")
	u, err := url.Parse(raw)
	if len(raw) > 4096 || err != nil || !validPreviewURL(u) {
		return noWebsitePreview
	}
	select {
	case previewWaiters <- struct{}{}:
		defer func() { <-previewWaiters }()
	default:
		return problem{429, "网站预览繁忙"}
	}
	select {
	case previewSlots <- struct{}{}:
		defer func() { <-previewSlots }()
	case <-r.Context().Done():
		return noWebsitePreview
	case <-time.After(6 * time.Second):
		return problem{429, "网站预览繁忙"}
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		return noWebsitePreview
	}
	req.Header.Set("User-Agent", "Knovia-Link-Preview/1.0")
	resp, err := previewClient.Do(req)
	if err != nil {
		return noWebsitePreview
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return noWebsitePreview
	}
	return consume(resp)
}

func compactPreviewText(value string, limit int) string {
	runes := []rune(strings.Join(strings.Fields(value), " "))
	if len(runes) > limit {
		return string(runes[:limit])
	}
	return string(runes)
}

func readPreviewMetadata(reader io.Reader, origin *url.URL) (websiteCard, error) {
	meta := make(map[string]string)
	title := ""
	scan := html.NewTokenizer(io.LimitReader(reader, 512<<10))
head:
	for {
		switch scan.Next() {
		case html.ErrorToken:
			if !errors.Is(scan.Err(), io.EOF) {
				return websiteCard{}, noWebsitePreview
			}
			break head
		case html.EndTagToken:
			name, _ := scan.TagName()
			if string(name) == "head" {
				break head
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			token := scan.Token()
			switch token.Data {
			case "body":
				break head
			case "title":
				if scan.Next() == html.TextToken {
					title = string(scan.Text())
				}
			case "meta":
				var key, value string
				for _, attr := range token.Attr {
					switch attr.Key {
					case "property", "name":
						key = strings.ToLower(attr.Val)
					case "content":
						value = attr.Val
					}
				}
				switch key {
				case "og:title", "og:description", "description", "og:image", "og:site_name":
					if meta[key] == "" {
						meta[key] = value
					}
				}
			}
		}
	}
	if meta["og:title"] != "" {
		title = meta["og:title"]
	}
	description := meta["og:description"]
	if description == "" {
		description = meta["description"]
	}
	card := websiteCard{Title: compactPreviewText(title, 220), Description: compactPreviewText(description, 480), Site: compactPreviewText(meta["og:site_name"], 100)}
	if card.Title == "" && card.Description == "" {
		return card, noWebsitePreview
	}
	if card.Site == "" {
		card.Site = origin.Hostname()
	}
	if raw := meta["og:image"]; raw != "" && len(raw) <= 4096 {
		if image, err := origin.Parse(raw); err == nil && validPreviewURL(image) {
			card.Image = image.String()
		}
	}
	return card, nil
}

func (s *Server) websitePreview(w http.ResponseWriter, r *http.Request, user User) error {
	return s.withPreview(r, user, func(resp *http.Response) error {
		kind, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
		if kind != "text/html" && kind != "application/xhtml+xml" {
			return noWebsitePreview
		}
		reader, err := charset.NewReader(io.LimitReader(resp.Body, 512<<10), resp.Header.Get("Content-Type"))
		if err != nil {
			return noWebsitePreview
		}
		card, err := readPreviewMetadata(reader, resp.Request.URL)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "private, no-store")
		write(w, 200, card)
		return nil
	})
}

func (s *Server) websitePreviewThumbnail(w http.ResponseWriter, r *http.Request, user User) error {
	return s.withPreview(r, user, func(resp *http.Response) error {
		const maxBytes = 3 << 20
		if resp.ContentLength > maxBytes {
			return noWebsitePreview
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
		if err != nil || len(body) > maxBytes {
			return noWebsitePreview
		}
		kind := http.DetectContentType(body)
		switch kind {
		case "image/jpeg", "image/png", "image/gif", "image/webp":
		default:
			return noWebsitePreview
		}
		w.Header().Set("Content-Type", kind)
		w.Header().Set("Cache-Control", "private, no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, err = w.Write(body)
		return err
	})
}
