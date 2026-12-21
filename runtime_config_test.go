package main

import (
	"archive/zip"
	"context"
	"encoding/json"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestVersionFlagPrintsBuildDate(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "knovia")
	const version = "25.02.03"
	build := exec.Command("go", "build", "-ldflags=-X main.buildVersion="+version, "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build Knovia: %v\n%s", err, out)
	}

	// The first launch of a freshly linked binary with embedded assets can take several seconds.
	const versionTimeout = 15 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), versionTimeout)
	defer cancel()
	data := filepath.Join(dir, "data")
	command := exec.CommandContext(ctx, binary, "-v", "-config", filepath.Join(dir, "missing.json"), "-data", data)
	out, err := command.CombinedOutput()
	if err != nil && ctx.Err() == context.DeadlineExceeded {
		t.Fatalf("knovia -v timed out after %s (%v), output %q", versionTimeout, err, out)
	}
	if err != nil || string(out) != version+"\n" {
		t.Fatalf("knovia -v = %q (%v), want %q", out, err, version+"\n")
	}
	if _, err := os.Stat(data); !os.IsNotExist(err) {
		t.Fatalf("knovia -v must leave the data directory unopened, stat error: %v", err)
	}
}

func TestParseRuntimeOptionsLoadsConfig(t *testing.T) {
	path := writeRuntimeConfig(t, `{"listen":"127.0.0.1:9090","data":"pages","base_path":"/docs","secure_cookie":true,"trusted_proxies":"127.0.0.1/32"}`)
	got, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), []string{"-config", path, "-backup", "backup.zip"})
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:9090", Data: filepath.Join(filepath.Dir(path), "pages"), BasePath: "/docs", SecureCookie: true, TrustedProxies: "127.0.0.1/32", Backup: "backup.zip"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsExplicitFlagsOverrideConfig(t *testing.T) {
	path := writeRuntimeConfig(t, `{"listen":"127.0.0.1:9090","data":"pages","base_path":"/docs","secure_cookie":true,"trusted_proxies":"127.0.0.1/32"}`)
	args := []string{"-listen", "127.0.0.1:8080", "-data", "cli-data", "-base-path=", "-config", path, "-secure-cookie=false", "-trusted-proxies="}
	got, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), args)
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:8080", Data: "cli-data"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsKeepsDefaultsForOmittedSettings(t *testing.T) {
	path := writeRuntimeConfig(t, `{"base_path":"/docs"}`)
	got, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), []string{"-config", path})
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "127.0.0.1:8080", Data: "data", BasePath: "/docs"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("options = %+v, want %+v", got, want)
	}
}

func TestParseRuntimeOptionsKeepsLegacyFlags(t *testing.T) {
	args := []string{"-listen", "localhost:8000", "-data", "pages", "-base-path", "/docs", "-secure-cookie", "-backup", "backup.zip"}
	got, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), args)
	if err != nil {
		t.Fatal(err)
	}
	want := runtimeOptions{Listen: "localhost:8000", Data: "pages", BasePath: "/docs", SecureCookie: true, Backup: "backup.zip"}
	if !reflect.DeepEqual(got, want) {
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
			_, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), []string{"-config", path})
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("expected an error naming the config file, got %v", err)
			}
		})
	}
}

func writeRuntimeConfig(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "knovia.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVerifyBackupCLI(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "knovia")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v, %s", err, out)
	}
	archive := filepath.Join(dir, "site.zip")
	if out, err := exec.Command(binary, "-data", filepath.Join(dir, "site"), "-backup", archive).CombinedOutput(); err != nil {
		t.Fatalf("backup: %v, %s", err, out)
	}
	unused := filepath.Join(dir, "never-open")
	legacy := filepath.Join(dir, "legacy.zip")
	original, err := zip.OpenReader(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	copyFile, err := os.Create(legacy)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(copyFile)
	for _, entry := range original.File {
		if entry.Name != "manifest.json" {
			if err := w.Copy(entry); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := copyFile.Close(); err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		file, status string
		code         int
	}{{archive, "verified", 0}, {legacy, "partial", 2}, {filepath.Join(dir, "missing"), "failed", 1}} {
		cmd := exec.Command(binary, "-data", unused, "-verify-backup", scenario.file, "-json")
		out, _ := cmd.CombinedOutput()
		var report struct{ Status string }
		if json.Unmarshal(out, &report) != nil || report.Status != scenario.status || cmd.ProcessState.ExitCode() != scenario.code {
			t.Fatalf("invalid result: %s exit=%d", out, cmd.ProcessState.ExitCode())
		}
	}
	var drill struct {
		Status string
		Drill  struct {
			Status, Version string
			Completed       int64
		}
	}
	out, err := exec.Command(binary, "-data", unused, "-verify-backup", archive, "-drill", "-json").CombinedOutput()
	if err != nil || json.Unmarshal(out, &drill) != nil || drill.Status != "verified" || drill.Drill.Status != "passed" || drill.Drill.Version == "" || drill.Drill.Completed <= 0 {
		t.Fatalf("drill failed %v, %s", err, out)
	}
	newDir := filepath.Join(dir, "restored")
	out, err = exec.Command(binary, "-restore-backup", archive, "-into", newDir, "-json").CombinedOutput()
	var restored struct {
		Status  string
		Restore *struct{ HeldMail int64 }
	}
	if err != nil || json.Unmarshal(out, &restored) != nil || restored.Status != "verified" || restored.Restore == nil {
		t.Fatalf("restore failed %v, %s", err, out)
	}
	if err = exec.Command(binary, "-restore-backup", archive, "-into", newDir).Run(); err == nil {
		t.Fatal("overwrote restored site")
	}
	if out, err = exec.Command(binary, "-restored-mail", "discard", "-data", filepath.Join(newDir, "data")).CombinedOutput(); err != nil {
		t.Fatalf("mail quarantine failed %v, %s", err, out)
	}
	if err = exec.Command(binary, "-drill", "-v").Run(); err == nil {
		t.Fatal("standalone -drill accepted")
	}
	if runtime.GOOS != "windows" {
		root := t.TempDir()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, "-verify-backup", archive, "-drill", "-json")
		cmd.Env = append(os.Environ(), "TMPDIR="+root)
		if err = cmd.Start(); err != nil {
			t.Fatal(err)
		}
		observed := false
		for ctx.Err() == nil {
			copies, _ := filepath.Glob(filepath.Join(root, "knovia-check-*", "uploads"))
			if len(copies) > 0 {
				observed = true
				_ = cmd.Process.Signal(os.Interrupt)
				break
			}
			time.Sleep(time.Millisecond)
		}
		err = cmd.Wait()
		left, _ := filepath.Glob(filepath.Join(root, "knovia-check-*"))
		if !observed || err == nil || len(left) != 0 {
			t.Fatalf("interrupted drill observed=%v, err=%v, leftovers=%v", observed, err, left)
		}
	}
	if _, err := os.Stat(unused); !os.IsNotExist(err) {
		t.Fatal("verification opened the workspace")
	}
	if err := exec.Command(binary, "-verify-backup", archive, "-backup", filepath.Join(dir, "other.zip")).Run(); err == nil {
		t.Fatal("simultaneous backup and validation accepted")
	}
}

func TestRestoreCommandFlags(t *testing.T) {
	for _, tc := range []struct {
		args  string
		valid bool
	}{
		{"-restore-backup safe.zip -into new -json", true},
		{"-restored-mail discard -data new/data", true},
		{"-restore-backup safe.zip", false}, {"-restore-backup safe.zip -into new -config config.json", false},
		{"-restore-backup safe.zip -into new -data live", false}, {"-restore-backup safe.zip -into new -drill", false},
		{"-restored-mail ignore -data live", false}, {"-restored-mail resume", false}, {"-into new", false}, {"-data new/data -- -restored-mail discard", false},
	} {
		_, err := parseRuntimeOptions(flag.NewFlagSet("restore", flag.ContinueOnError), strings.Fields(tc.args))
		if (err == nil) != tc.valid {
			t.Errorf("parse %q %v", tc.args, err)
		}
	}
}

func TestIdentityConfigRequiresSecretReference(t *testing.T) {
	config := `{"base_path":"/wiki","secure_cookie":true,"identity_site":"https://kb.example.test/wiki","identity_providers":[
		{"key":"github-com","type":"github","name":"GitHub","client_id":"public-app","secret_env":"KNOVIA_GITHUB_SECRET"},
		{"key":"corp","type":"oidc","name":"Corporate","client_id":"public-app","secret_env":"KNOVIA_OIDC_SECRET","issuer":"https://id.example.test","authorization_url":"https://id.example.test/auth","token_url":"https://id.example.test/token","jwks_url":"https://id.example.test/keys"}]}`
	args := func(raw string) error {
		_, err := parseRuntimeOptions(flag.NewFlagSet("knovia", flag.ContinueOnError), []string{"-config", writeRuntimeConfig(t, raw)})
		return err
	}
	if err := args(config); err != nil {
		t.Fatal(err)
	}
	if err := args(strings.Replace(config, "secret_env", "client_secret", 1)); err == nil {
		t.Fatal("accepted a literal secret")
	}
}

func TestMattermostOperatorConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(`{"mattermost_webhooks":[{"key":"staff","name":"Staff","host":"chat.test","url_env":"KNOVIA_MM_STAFF","private_ip":"10.1.2.3"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	var o runtimeOptions
	if err := readRuntimeConfig(path, &o); err != nil {
		t.Fatal(err)
	}
}
