package knovia

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
)

type language string

func (l language) valid() bool {
	return l == "zh-CN" || l == "zh-TW" || l == "en"
}

//go:embed messages.json
var messageData []byte

var messages map[string]map[language]string

func init() {
	if err := json.Unmarshal(messageData, &messages); err != nil {
		panic(err)
	}
}

func (l language) text(source string) string {
	if translated := messages[source][l]; translated != "" {
		return translated
	}
	return source
}

// Use only when displaying a page the recipient can read. An empty string
// may also denote an inaccessible page in projected links and share paths.
func (l language) pageTitle(title string) string {
	if title == "" {
		return l.text("未命名页面")
	}
	return title
}

func (s *Server) defaultLanguage() language {
	var lang language
	if err := s.readers.QueryRow("SELECT language FROM workspace_language WHERE singleton=1").Scan(&lang); err != nil {
		return "en"
	}
	return lang
}

func (s *Server) entryPreferences(r *http.Request) (language, bool) {
	if user, err := s.user(r); err == nil && user.lang.valid() {
		return user.lang, user.ID != 0
	}
	return s.defaultLanguage(), false
}

func (s *Server) mailLanguage(email string) language {
	var lang language
	err := s.readers.QueryRow(`SELECT coalesce((SELECT a.language FROM account_languages a
		JOIN users u ON u.id=a.user_id WHERE u.email=?),language) FROM workspace_language WHERE singleton=1`, email).Scan(&lang)
	if err != nil {
		return "en"
	}
	return lang
}

func (l language) localizeHTML(page []byte) []byte {
	page = bytes.Replace(page, []byte("Knovia · Collaborative knowledge base"), []byte(l.text("Knovia · 协作知识库")), 1)
	page = bytes.Replace(page, []byte(`lang="en"`), []byte(`lang="`+l+`"`), 1)
	for _, key := range []string{"分享链接不可用", "请联系分享人，重新获取可用的链接。"} {
		page = bytes.ReplaceAll(page, []byte(key), []byte(l.text(key)))
	}
	return page
}

func (s *Server) languageSettings(w http.ResponseWriter, r *http.Request, user User) error {
	if !user.Admin {
		return problem{403, "需要管理员权限"}
	}
	var settings struct {
		Default language `json:"defaultLanguage"`
	}
	if r.Method == http.MethodGet {
		if err := s.readers.QueryRowContext(r.Context(), "SELECT language FROM workspace_language WHERE singleton=1").Scan(&settings.Default); err != nil {
			return err
		}
	} else {
		if err := read(w, r, &settings); err != nil {
			return err
		}
		if !settings.Default.valid() {
			return problem{400, "请选择有效的语言"}
		}
		if err := s.changeWorkspaceSetting(r, user.ID, "settings.language", "defaultLanguage", "UPDATE workspace_language SET language=?1 WHERE singleton=1 AND language<>?1", settings.Default); err != nil {
			return err
		}
	}
	write(w, http.StatusOK, settings)
	return nil
}

// Older and current share events store counts as text. Only interpret these
// fixed event formats, never titles, author names or free-form comments.
var shareCounts = regexp.MustCompile(`^(同意|拒绝|撤回|共) ([0-9]+) 页$`)

func (l language) shareDetail(detail string) string {
	if l == "" || l == "zh-CN" {
		return detail
	}
	parts := strings.Split(detail, "、")
	for i, part := range parts {
		if m := shareCounts.FindStringSubmatch(part); m != nil {
			parts[i] = strings.Replace(l.text(m[1]+" %s 页"), "%s", m[2], 1)
		} else {
			parts[i] = l.text(part)
		}
	}
	return strings.Join(parts, l.text("、"))
}
