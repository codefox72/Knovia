package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRuntimeOptionsLoadsConfig(t *testing.T) {
	path := writeRuntimeConfig(t, `{"listen":"127.0.0.1:9090","data":"pages","base_path":"/docs","secure_cookie":true}`)
	got, err := parseRuntimeOptions(flag.NewFlagSet("wenku", flag.ContinueOnError), []string{"-config", path, "-backup", "backup.zip"})
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:9090", Data: filepath.Join(filepath.Dir(path), "pages"), BasePath: "/docs", SecureCookie: true, Backup: "backup.zip"}
	if got != want {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsExplicitFlagsOverrideConfig(t *testing.T) {
	path := writeRuntimeConfig(t, `{"listen":"127.0.0.1:9090","data":"pages","base_path":"/docs","secure_cookie":true}`)
	args := []string{"-listen", "127.0.0.1:8080", "-data", "cli-data", "-base-path=", "-config", path, "-secure-cookie=false"}
	got, err := parseRuntimeOptions(flag.NewFlagSet("wenku", flag.ContinueOnError), args)
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:8080", Data: "cli-data"}
	if got != want {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsKeepsDefaultsForOmittedSettings(t *testing.T) {
	path := writeRuntimeConfig(t, `{"base_path":"/docs"}`)
	got, err := parseRuntimeOptions(flag.NewFlagSet("wenku", flag.ContinueOnError), []string{"-config", path})
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:8080", Data: "data", BasePath: "/docs"}
	if got != want {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsKeepsLegacyFlags(t *testing.T) {
	args := []string{"-listen", "localhost:8000", "-data", "pages", "-base-path", "/docs", "-secure-cookie", "-backup", "backup.zip"}
	got, err := parseRuntimeOptions(flag.NewFlagSet("wenku", flag.ContinueOnError), args)
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "localhost:8000", Data: "pages", BasePath: "/docs", SecureCookie: true, Backup: "backup.zip"}
	if got != want {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsRejectsInvalidConfig(t *testing.T) {
	for _, test := range []struct{ name, content string }{
		{name: "unknown field", content: `{"secure-cookie":true}`},
		{name: "incorrect type", content: `{"secure_cookie":"true"}`},
		{name: "null", content: `null`},
		{name: "array", content: `[]`},
		{name: "malformed", content: `{"data":`},
		{name: "multiple values", content: `{} {}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			path := writeRuntimeConfig(t, test.content)
			_, err := parseRuntimeOptions(flag.NewFlagSet("wenku", flag.ContinueOnError), []string{"-config", path})
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("expected an error naming the config file, got %v", err)
			}
		})
	}
}

func writeRuntimeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wenku.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
