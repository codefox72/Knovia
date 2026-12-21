package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGroupWebhookRuntime(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for _, c := range []struct {
		raw string
		ok  bool
	}{
		{`{"group_webhooks":[{"key":"fs","name":"FS","platform":"feishu","host":"example.test","private_ip":"127.0.0.1","url_env":"HOOK","secret_env":"KEY"}]}`, true},
		{`{"group_webhooks":[{"url":"https://example.test/hook"}]}`, false},
		{`{"group_webhooks":[{"secret":"literal"}]}`, false},
	} {
		if err := os.WriteFile(p, []byte(c.raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := readRuntimeConfig(p, &runtimeOptions{}); (err == nil) != c.ok {
			t.Fatalf("config accepted=%v, wanted %v: %v", err == nil, c.ok, err)
		}
	}
}

func TestWebhookUnifiedRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "site.json")
	read := func(data string) (runtimeOptions, error) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		var opts runtimeOptions
		return opts, readRuntimeConfig(path, &opts)
	}
	opts, err := read(`{"webhooks":[
 {"key":"inbox","name":"Inbox","platform":"mattermost","purpose":"direct","host":"chat.example.test","url_env":"INBOX","private_ip":"10.0.0.7"},
 {"key":"team","name":"Team","platform":"mattermost","purpose":"group","host":"chat.example.test","url_env":"TEAM"},
 {"key":"sync","name":"Sync","platform":"generic","purpose":"group","host":"events.example.test","url_env":"SYNC","secret_env":"SIGN"}
 ]}`)
	if err != nil {
		t.Fatal(err)
	}
	if len(opts.GroupWebhooks) != 2 || opts.GroupWebhooks[0].Platform != "mattermost" || opts.GroupWebhooks[1].SecretEnv != "SIGN" || len(opts.MattermostWebhooks) != 1 || opts.MattermostWebhooks[0].PrivateIP != "10.0.0.7" {
		t.Fatal("lost platform, credential or purpose")
	}
	opts, err = read(`{"webhooks":[
 {"key":"slack","name":"Slack","platform":"slack","purpose":"direct","secret_env":"SLACK_BOT"},
 {"key":"rocket","name":"Rocket.Chat","platform":"rocketchat","purpose":"direct","url_env":"ROCKET","host":"team.example.test","private_ip":"10.0.0.8"}
 ]}`)
	if err != nil || len(opts.MattermostWebhooks) != 2 || opts.MattermostWebhooks[0].SecretEnv != "SLACK_BOT" || opts.MattermostWebhooks[1].Platform != "rocketchat" || opts.MattermostWebhooks[1].PrivateIP != "10.0.0.8" {
		t.Fatal("invalid direct message platform configuration", err)
	}
	for _, bad := range []string{`"url_env":"OTHER"`, `"host":"other.example.test"`, `"private_ip":"127.0.0.1"`} {
		if _, err := read(`{"webhooks":[{"platform":"slack","purpose":"direct","secret_env":"SLACK_BOT",` + bad + `}]}`); err == nil {
			t.Fatal("accepted Slack API override")
		}
	}
	for _, bad := range []string{`{"platform":"generic","purpose":"direct"}`, `{"platform":"mattermost"}`, `{"platform":"mattermost","purpose":"direct","secret_env":"WRONG"}`, `{"platform":"generic","purpose":"group","url":"https://example.test/events"}`} {
		if _, err := read(`{"webhooks":[` + bad + `]}`); err == nil {
			t.Fatal("ambiguous or unprotected hook accepted")
		}
	}
}
