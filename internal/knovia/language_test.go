package knovia

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestLanguageInheritance(t *testing.T) {
	f := setupLanguageFixture(t, "")
	f.addAccountTestMember()
	guest := browser(t)
	check := func(client *http.Client, fallback, effective string) {
		t.Helper()
		var session struct{ DefaultLanguage, Language string }
		f.request(client, "GET", "/api/session", 200, nil, &session)
		if session.DefaultLanguage != fallback || session.Language != effective {
			t.Fatalf("languages = %+v, want %s/%s", session, fallback, effective)
		}
	}
	check(guest, "en", "en")
	const path = "/api/admin/language"
	set := map[string]string{"defaultLanguage": "en"}
	f.request(guest, "PUT", path, 401, set, nil)
	f.request(f.member, "PUT", path, 403, set, nil)
	f.request(f.member, "GET", path, 403, nil, nil)
	f.request(f.admin, "PUT", path, 400, map[string]string{"defaultLanguage": "xx"}, nil)
	f.request(f.admin, "PUT", path, 200, set, nil)
	check(guest, "en", "en")
	check(f.member, "en", "en")
	const prefs = "/api/account/preferences"
	f.request(f.member, "PUT", prefs, 400, map[string]string{"theme": "dark", "language": "xx"}, nil)
	f.request(f.member, "PUT", prefs, 200, map[string]string{"theme": "dark", "language": "zh-TW"}, nil)
	f.request(f.member, "PUT", prefs, 200, map[string]string{"theme": "light"}, nil)
	var saved struct{ Language string }
	f.request(f.member, "GET", prefs, 200, nil, &saved)
	if saved.Language != "zh-TW" {
		t.Fatalf("older client cleared language: %+v", saved)
	}
	f.request(f.admin, "PUT", path, 200, map[string]string{"defaultLanguage": "zh-CN"}, nil)
	f.app.Close()
	f.start()
	check(f.admin, "zh-CN", "zh-CN")
	check(f.member, "zh-CN", "zh-TW")
	f.request(f.member, "PUT", prefs, 200, map[string]string{"theme": "dark", "language": ""}, nil)
	check(f.member, "zh-CN", "zh-CN")
}

func TestLanguageUpgradeAndMail(t *testing.T) {
	f := setupFixture(t)
	path := "/api/account/preferences"
	f.request(f.admin, "PUT", path, 200, map[string]any{"theme": "dark", "outline": true}, nil)
	// Simulate an existing workspace from before language settings were added.
	if _, err := f.app.db.Exec("DROP TABLE account_languages; DROP TABLE workspace_language"); err != nil {
		t.Fatal(err)
	}
	f.app.Close()
	f.start()
	var prefs userPreferences
	f.request(f.admin, "GET", path, 200, nil, &prefs)
	if prefs.Language == nil || *prefs.Language != "" || prefs.Theme != "dark" || prefs.Outline == nil || !*prefs.Outline {
		t.Fatalf("upgraded settings: %+v", prefs)
	}
	if lang := f.app.mailLanguage("admin@example.test"); lang != "en" {
		t.Fatalf("upgrade default: %s", lang)
	}
	f.request(f.admin, "PUT", path, 200, map[string]string{"theme": "dark", "language": "zh-TW"}, nil)
	lang := f.app.mailLanguage("admin@example.test")
	if lang != "zh-TW" || f.app.mailLanguage("new@example.test") != "en" {
		t.Fatal("mail did not respect recipient language")
	}
	var failure struct{ Error string }
	f.request(f.admin, "PUT", path, 400, map[string]string{"theme": "invalid"}, &failure)
	if failure.Error != "請選擇有效的佈景主題" {
		t.Fatalf("localized error: %s", failure.Error)
	}
	subject, body := lang.notificationMessage("https://example.test/", []notification{{Kind: "commentReply", Title: "保存", Page: 1, Request: 2}})
	if subject != "Knovia · 有人回覆了你的評論" || !strings.Contains(body, "「保存」") || !strings.Contains(body, "?page=1&comment=2") {
		t.Fatalf("localized notification: %s %s", subject, body)
	}
}

func TestMessageTranslations(t *testing.T) {
	verbs := regexp.MustCompile(`%[sd]`)
	for source, translations := range messages {
		for _, lang := range []language{"en", "zh-TW"} {
			value := translations[lang]
			if value == "" || strings.Join(verbs.FindAllString(source, -1), "") != strings.Join(verbs.FindAllString(value, -1), "") {
				t.Errorf("invalid %s format for %q: %q", lang, source, value)
			}
		}
	}
}

// A dictionary-only check cannot detect a message missing in every language.
func TestServerMessageCoverage(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil || len(files) == 0 {
		t.Fatalf("server source files: %v", err)
	}
	fs := gotoken.NewFileSet()
	check := func(expr ast.Expr) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != gotoken.STRING {
			return
		}
		key, err := strconv.Unquote(lit.Value)
		if err != nil {
			t.Fatal(err)
		}
		// The external REST API uses empty messages for status-only errors.
		if _, found := messages[key]; key != "" && !found {
			t.Errorf("%s: missing server message %q", fs.Position(lit.Pos()), key)
		}
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		tree, err := parser.ParseFile(fs, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(tree, func(n ast.Node) bool {
			switch v := n.(type) {
			case *ast.CompositeLit:
				if id, ok := v.Type.(*ast.Ident); ok && id.Name == "problem" {
					for i, field := range v.Elts {
						if pair, ok := field.(*ast.KeyValueExpr); ok {
							if key, ok := pair.Key.(*ast.Ident); ok && key.Name == "message" {
								check(pair.Value)
							}
						} else if i == 1 {
							check(field)
						}
					}
				}
			case *ast.CallExpr:
				if method, ok := v.Fun.(*ast.SelectorExpr); ok && method.Sel.Name == "text" && len(v.Args) == 1 {
					check(v.Args[0])
				}
			}
			return true
		})
	}
}
