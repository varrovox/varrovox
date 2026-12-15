package cli

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

type Profile struct {
	URL            string `toml:"url" json:"url"`
	Token          string `toml:"token,omitempty" json:"token,omitempty"`
	CFClientID     string `toml:"cf_client_id,omitempty" json:"cf_client_id,omitempty"`
	CFClientSecret string `toml:"cf_client_secret,omitempty" json:"cf_client_secret,omitempty"`
}

type ConfigFile struct {
	DefaultProfile string             `toml:"default_profile" json:"default_profile"`
	Profiles       map[string]Profile `toml:"profiles" json:"profiles"`
}

// DefaultConfigPath resolves ${XDG_CONFIG_HOME:-~/.config}/varrovox/config.toml explicitly.
func DefaultConfigPath() (string, error) {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "varrovox", "config.toml"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "varrovox", "config.toml"), nil
}

func LoadConfigFile(path string) (ConfigFile, error) {
	cfg := ConfigFile{Profiles: map[string]Profile{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cfg, nil
		}
		return cfg, fmt.Errorf("read config %s: %w", path, err)
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, fmt.Errorf("parse config %s: %w", path, err)
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]Profile{}
	}
	return cfg, nil
}

// SaveConfigFile writes config.toml atomically with 0700 dir and 0600 file permissions.
func SaveConfigFile(path string, cfg ConfigFile) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir %s: %w", dir, err)
	}
	_ = os.Chmod(dir, 0o700)

	var buf bytes.Buffer
	enc := toml.NewEncoder(&buf)
	if err := enc.Encode(cfg); err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".config-*.toml")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpName) }
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if _, err := tmp.Write(buf.Bytes()); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		cleanup()
		return fmt.Errorf("replace config %s: %w", path, err)
	}
	return nil
}

type ResolvedConfig struct {
	ProfileName    string `json:"profile"`
	URL            string `json:"url"`
	Token          string `json:"token,omitempty"`
	CFClientID     string `json:"cf_client_id,omitempty"`
	CFClientSecret string `json:"cf_client_secret,omitempty"`
	ConfigPath     string `json:"config_path"`
}

func RedactToken(tok string) string {
	tok = strings.TrimSpace(tok)
	if tok == "" {
		return ""
	}
	if len(tok) <= 12 {
		return "****"
	}
	return tok[:12] + "…"
}

func RedactSecret(sec string) string {
	if strings.TrimSpace(sec) == "" {
		return ""
	}
	return "****"
}

func (r ResolvedConfig) Redacted() ResolvedConfig {
	out := r
	out.Token = RedactToken(out.Token)
	out.CFClientSecret = RedactSecret(out.CFClientSecret)
	return out
}

// ResolveConfig merges profile config, environment variables, and CLI flags.
// Precedence: CLI flags > env vars > config.toml profile.
func ResolveConfig(configPath string, opts GlobalOpts, getenv func(string) string) (ResolvedConfig, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	if configPath == "" {
		var err error
		configPath, err = DefaultConfigPath()
		if err != nil {
			return ResolvedConfig{}, err
		}
	}
	cf, err := LoadConfigFile(configPath)
	if err != nil {
		return ResolvedConfig{}, err
	}

	profileName := strings.TrimSpace(opts.Profile)
	if profileName == "" {
		profileName = strings.TrimSpace(getenv("VARROVOX_PROFILE"))
	}
	if profileName == "" {
		profileName = strings.TrimSpace(cf.DefaultProfile)
	}
	if profileName == "" {
		profileName = "default"
	}

	prof := cf.Profiles[profileName]
	if opts.Profile != "" {
		if _, exists := cf.Profiles[profileName]; !exists {
			return ResolvedConfig{}, &CLIError{
				Code:    ExitUsage,
				Message: fmt.Sprintf("profile %q not found in %s", profileName, configPath),
			}
		}
	}

	res := ResolvedConfig{
		ProfileName:    profileName,
		URL:            strings.TrimRight(strings.TrimSpace(prof.URL), "/"),
		Token:          strings.TrimSpace(prof.Token),
		CFClientID:     strings.TrimSpace(prof.CFClientID),
		CFClientSecret: strings.TrimSpace(prof.CFClientSecret),
		ConfigPath:     configPath,
	}

	if v := strings.TrimSpace(getenv("VARROVOX_URL")); v != "" {
		res.URL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(getenv("VARROVOX_TOKEN")); v != "" {
		res.Token = v
	}
	if v := strings.TrimSpace(getenv("VARROVOX_CF_CLIENT_ID")); v != "" {
		res.CFClientID = v
	}
	if v := strings.TrimSpace(getenv("VARROVOX_CF_CLIENT_SECRET")); v != "" {
		res.CFClientSecret = v
	}

	if v := strings.TrimSpace(opts.URL); v != "" {
		res.URL = strings.TrimRight(v, "/")
	}
	if v := strings.TrimSpace(opts.Token); v != "" {
		res.Token = v
	}
	if v := strings.TrimSpace(opts.CFClientID); v != "" {
		res.CFClientID = v
	}
	if v := strings.TrimSpace(opts.CFClientSecret); v != "" {
		res.CFClientSecret = v
	}

	if res.URL == "" {
		res.URL = "http://localhost:8080"
	}
	return res, nil
}
