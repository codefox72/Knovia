package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"local/knovia/internal/knovia"
)

// Both delivery modes use the same protected destination format. Keep
// accepting the two original lists without changing their identifiers.
type webhookConfig struct {
	knovia.GroupWebhook
	Purpose string `json:"purpose"`
}

type runtimeOptions struct {
	Webhooks           []webhookConfig               `json:"webhooks"`
	ExternalAnswers    *knovia.ExternalAnswersConfig `json:"external_answers"`
	LocalAnswers       *knovia.LocalAnswersConfig    `json:"local_answers"`
	GroupWebhooks      []knovia.GroupWebhook         `json:"group_webhooks"`
	MattermostWebhooks []knovia.MattermostWebhook    `json:"mattermost_webhooks"`
	IdentitySite       string                        `json:"identity_site"`
	IdentityProviders  []knovia.IdentityProvider     `json:"identity_providers"`
	BackupDirectories  map[string]string             `json:"backup_directories"`
	TrustedProxies     string                        `json:"trusted_proxies"`
	Listen             string                        `json:"listen"`
	Data               string                        `json:"data"`
	BasePath           string                        `json:"base_path"`
	SecureCookie       bool                          `json:"secure_cookie"`
	Backup             string                        `json:"-"`
	RestoreBackup      string                        `json:"-"`
	Into               string                        `json:"-"`
	RestoredMail       string                        `json:"-"`
	VerifyBackup       string                        `json:"-"`
	Drill              bool                          `json:"-"`
	JSON               bool                          `json:"-"`
	ShowVersion        bool                          `json:"-"`
}

func parseRuntimeOptions(flags *flag.FlagSet, args []string) (runtimeOptions, error) {
	defaults := runtimeOptions{Listen: "127.0.0.1:8080", Data: "data"}
	cli := defaults
	var configPath string
	flags.StringVar(&configPath, "config", "", "path to a JSON configuration file")
	flags.StringVar(&cli.TrustedProxies, "trusted-proxies", "", "comma-separated proxy CIDRs that overwrite X-Real-IP")
	flags.StringVar(&cli.Listen, "listen", defaults.Listen, "HTTP listen address")
	flags.StringVar(&cli.Data, "data", defaults.Data, "data directory")
	flags.StringVar(&cli.BasePath, "base-path", defaults.BasePath, "public URL prefix, for example /knovia")
	flags.BoolVar(&cli.SecureCookie, "secure-cookie", defaults.SecureCookie, "require HTTPS for session cookies behind a TLS proxy")
	flags.StringVar(&cli.Backup, "backup", defaults.Backup, "write a ZIP backup while the service is stopped")
	flags.StringVar(&cli.VerifyBackup, "verify-backup", "", "check a backup ZIP offline without opening a data directory")
	flags.StringVar(&cli.RestoreBackup, "restore-backup", "", "restore a trusted complete ZIP into a fresh directory")
	flags.StringVar(&cli.Into, "into", "", "new directory to contain restored data/")
	flags.StringVar(&cli.RestoredMail, "restored-mail", "", "discard or resume held email with the restored service stopped")
	flags.BoolVar(&cli.Drill, "drill", false, "exercise an isolated restore after verification")
	flags.BoolVar(&cli.JSON, "json", false, "print the verification report in JSON")
	flags.BoolVar(&cli.ShowVersion, "v", false, "print the build version and exit")
	if err := flags.Parse(args); err != nil {
		return runtimeOptions{}, err
	}
	if flags.NArg() != 0 {
		return runtimeOptions{}, errors.New("unexpected positional arguments")
	}
	set := map[string]bool{}
	flags.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if set["restore-backup"] || set["into"] {
		if cli.RestoreBackup == "" || cli.Into == "" || len(set) > 2 && (!set["json"] || len(set) != 3) {
			return runtimeOptions{}, errors.New("use -restore-backup FILE -into NEW_DIRECTORY [-json] alone")
		}
		return cli, nil
	}
	if set["restored-mail"] {
		if !set["data"] || cli.Data == "" || len(set) != 2 || (cli.RestoredMail != "resume" && cli.RestoredMail != "discard") {
			return runtimeOptions{}, errors.New("use -restored-mail resume|discard -data RESTORED_DATA alone")
		}
		return cli, nil
	}
	verify := set["verify-backup"]
	if verify && (cli.VerifyBackup == "" || cli.Backup != "" || cli.ShowVersion) {
		return runtimeOptions{}, errors.New("use -verify-backup FILE independently of -backup and -v")
	}
	if cli.Drill && !verify {
		return runtimeOptions{}, errors.New("-drill requires -verify-backup")
	}
	if cli.JSON && !verify {
		return runtimeOptions{}, errors.New("-json requires -verify-backup")
	}
	if cli.ShowVersion || verify || configPath == "" {
		return cli, nil
	}

	options := defaults
	options.Data = ""
	if err := readRuntimeConfig(configPath, &options); err != nil {
		return runtimeOptions{}, fmt.Errorf("read config %q: %w", configPath, err)
	}
	if options.Data == "" {
		options.Data = defaults.Data
	} else if !filepath.IsAbs(options.Data) {
		options.Data = filepath.Join(filepath.Dir(configPath), options.Data)
	}
	options.Backup = cli.Backup
	flags.Visit(func(setting *flag.Flag) {
		switch setting.Name {
		case "trusted-proxies":
			options.TrustedProxies = cli.TrustedProxies
		case "listen":
			options.Listen = cli.Listen
		case "data":
			options.Data = cli.Data
		case "base-path":
			options.BasePath = cli.BasePath
		case "secure-cookie":
			options.SecureCookie = cli.SecureCookie
		}
	})
	return options, nil
}

func readRuntimeConfig(path string, options *runtimeOptions) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()

	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&options); err != nil {
		return err
	}
	if options == nil {
		return errors.New("expected a JSON object")
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		if err != nil {
			return err
		}
		return errors.New("expected a single JSON object")
	}
	for _, h := range options.Webhooks {
		switch h.Purpose {
		case "group":
			options.GroupWebhooks = append(options.GroupWebhooks, h.GroupWebhook)
		case "direct":
			switch h.Platform {
			case "mattermost", "rocketchat":
				if h.SecretEnv != "" || h.URLEnv == "" {
					return errors.New("direct webhooks require url_env without a separate signing secret")
				}
			case "slack":
				if h.SecretEnv == "" || h.URLEnv != "" || h.PrivateIP != "" || h.Host != "" && h.Host != "slack.com" {
					return errors.New("Slack direct messages require secret_env and use the fixed Slack API")
				}
			default:
				return errors.New("unsupported direct message platform")
			}
			options.MattermostWebhooks = append(options.MattermostWebhooks, knovia.MattermostWebhook{Key: h.Key, Name: h.Name, Host: h.Host, URLEnv: h.URLEnv, PrivateIP: h.PrivateIP, Platform: h.Platform, SecretEnv: h.SecretEnv})
		default:
			return errors.New("webhook purpose must be group or direct")
		}
	}
	return nil
}
