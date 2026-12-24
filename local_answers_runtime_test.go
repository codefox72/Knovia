package main

import (
	"flag"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalAnswersRuntime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, tc := range []struct {
		config string
		valid  bool
	}{
		{`{"local_answers":{"endpoint":"http://127.0.0.1:9100/v1/chat/completions","model":"example","timeout_seconds":5}}`, true},
		{`{"local_answers":{"endpoint":"http://127.0.0.1:9100/v1/chat/completions","model":"example","daily_calls":100,"daily_tokens":12345678901}}`, true},
		{`{"local_answers":{"endpoint":"http://127.0.0.1:9100","model":"example","api_key":"secret"}}`, false},
	} {
		if err := os.WriteFile(path, []byte(tc.config), 0600); err != nil {
			t.Fatal(err)
		}
		_, err := parseRuntimeOptions(flag.NewFlagSet("test", flag.ContinueOnError), []string{"-config", path})
		if (err == nil) != tc.valid {
			t.Errorf("expected valid=%v, got %v", tc.valid, err)
		}
	}
}
