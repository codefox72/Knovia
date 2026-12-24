package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

func TestExternalAnswersRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		fields string
		valid  bool
	}{
		{`"key":"reader","name":"Demo","host":"127.0.0.1:9000","private_ip":"127.0.0.1","url_env":"ANSWER_URL","secret_env":"ANSWER_KEY","model":"reader","timeout_seconds":1,"daily_calls":10,"cost_micros":1000`, true},
		{`"proxy_env":"ANSWER_PROXY"`, true},
		{`"daily_calls":100,"daily_tokens":12345678901`, true},
		{`"proxy":"socks5h://127.0.0.1:1080"`, false},
		{`"secret":"inline"`, false},
		{`"endpoint":"https://127.0.0.1:9000"`, false},
	} {
		if err := os.WriteFile(path, []byte(`{"external_answers":{`+tc.fields+`}}`), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := parseRuntimeOptions(flag.NewFlagSet("test", flag.ContinueOnError), []string{"-config", path})
		if (err == nil) != tc.valid {
			t.Errorf("expected valid=%v, got %v", tc.valid, err)
		}
	}
}
