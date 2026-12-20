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
