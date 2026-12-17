package config

import "testing"

func TestValidateFailsClosedOnPartialAuthConfig(t *testing.T) {
	cases := []struct {
		name    string
		env     map[string]string
		wantErr bool
		mode    string
	}{
		{"no auth env -> local", map[string]string{}, false, "local"},
		{"explicit none", map[string]string{"VARROVOX_AUTH_MODE": "none"}, false, "none"},
		{"explicit local", map[string]string{"VARROVOX_AUTH_MODE": "local"}, false, "local"},
		{"full cloudflare", map[string]string{"VARROVOX_CF_ACCESS_TEAM_DOMAIN": "fam", "VARROVOX_CF_ACCESS_AUD": "aud"}, false, "cloudflare"},
		{"legacy E2A_ fallback works", map[string]string{"E2A_CF_ACCESS_TEAM_DOMAIN": "fam", "E2A_CF_ACCESS_AUD": "aud"}, false, "cloudflare"},
		{"team domain without aud", map[string]string{"VARROVOX_CF_ACCESS_TEAM_DOMAIN": "fam"}, true, ""},
		{"aud without team domain", map[string]string{"VARROVOX_CF_ACCESS_AUD": "aud"}, true, ""},
		{"partial cloudflare does not degrade to proxy", map[string]string{"VARROVOX_CF_ACCESS_TEAM_DOMAIN": "fam", "VARROVOX_TRUST_PROXY_USER_HEADER": "Remote-User"}, true, ""},
		{"explicit cloudflare without config", map[string]string{"VARROVOX_AUTH_MODE": "cloudflare"}, true, ""},
		{"unknown mode", map[string]string{"VARROVOX_AUTH_MODE": "cloudflair"}, true, ""},
		{"proxy with trusted cidr and ip", map[string]string{"VARROVOX_TRUST_PROXY_USER_HEADER": "Remote-User", "VARROVOX_TRUSTED_PROXIES": "172.18.0.0/16, 10.0.0.5"}, false, "proxy"},
		{"bad trusted proxy", map[string]string{"VARROVOX_TRUST_PROXY_USER_HEADER": "Remote-User", "VARROVOX_TRUSTED_PROXIES": "docker0"}, true, ""},
		{"initial admin user and password", map[string]string{"VARROVOX_INITIAL_ADMIN_USER": "admin", "VARROVOX_INITIAL_ADMIN_PASSWORD": "correct horse battery"}, false, "local"},
		{"initial admin user without password", map[string]string{"VARROVOX_INITIAL_ADMIN_USER": "admin"}, true, ""},
		{"initial admin password without user", map[string]string{"VARROVOX_INITIAL_ADMIN_PASSWORD": "correct horse battery"}, true, ""},
		{"initial admin password and password file conflict", map[string]string{"VARROVOX_INITIAL_ADMIN_USER": "admin", "VARROVOX_INITIAL_ADMIN_PASSWORD": "secret123", "VARROVOX_INITIAL_ADMIN_PASSWORD_FILE": "/tmp/pw"}, true, ""},
	}
	keys := []string{
		"VARROVOX_AUTH_MODE", "VARROVOX_CF_ACCESS_TEAM_DOMAIN", "VARROVOX_CF_ACCESS_AUD", "VARROVOX_TRUST_PROXY_USER_HEADER", "VARROVOX_TRUSTED_PROXIES",
		"VARROVOX_INITIAL_ADMIN_USER", "VARROVOX_INITIAL_ADMIN_PASSWORD", "VARROVOX_INITIAL_ADMIN_PASSWORD_FILE", "VARROVOX_INITIAL_ADMIN_NAME",
		"E2A_AUTH_MODE", "E2A_CF_ACCESS_TEAM_DOMAIN", "E2A_CF_ACCESS_AUD", "E2A_TRUST_PROXY_USER_HEADER", "E2A_TRUSTED_PROXIES",
		"E2A_INITIAL_ADMIN_USER", "E2A_INITIAL_ADMIN_PASSWORD", "E2A_INITIAL_ADMIN_PASSWORD_FILE", "E2A_INITIAL_ADMIN_NAME",
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, k := range keys {
				t.Setenv(k, tc.env[k])
			}
			cfg := Load()
			err := cfg.Validate()
			if (err != nil) != tc.wantErr {
				t.Fatalf("Validate() err = %v, wantErr %v", err, tc.wantErr)
			}
			if !tc.wantErr && cfg.AuthMode != tc.mode {
				t.Fatalf("AuthMode = %q, want %q", cfg.AuthMode, tc.mode)
			}
		})
	}
}

func TestDataDirDefaultsAndLegacyEnvOverride(t *testing.T) {
	t.Setenv("VARROVOX_DATA_DIR", "/data")
	t.Setenv("VARROVOX_DB_PATH", "")
	t.Setenv("E2A_DB_PATH", "/ssd/e2a.db")
	t.Setenv("VARROVOX_BOOKS_DIR", "")
	t.Setenv("E2A_BOOKS_DIR", "")

	cfg := Load()
	if cfg.DBPath != "/ssd/e2a.db" {
		t.Fatalf("DBPath = %q, want /ssd/e2a.db (legacy E2A_DB_PATH must override VARROVOX_DATA_DIR default)", cfg.DBPath)
	}
	if cfg.BooksDir != "/data/books" {
		t.Fatalf("BooksDir = %q, want /data/books", cfg.BooksDir)
	}
}

func TestDevOriginValidation(t *testing.T) {
	valid := []string{"", "http://localhost:5173", "https://dev.example.com"}
	for _, origin := range valid {
		cfg := Config{AuthMode: "none", DevOrigin: origin}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected valid DevOrigin %q, got err=%v", origin, err)
		}
	}
	invalid := []string{"*", "http://localhost:5173/path", "http://localhost:5173?x=1", "ftp://localhost:5173", "http://*.example.com", "not-a-url"}
	for _, origin := range invalid {
		cfg := Config{AuthMode: "none", DevOrigin: origin}
		if err := cfg.Validate(); err == nil {
			t.Fatalf("expected invalid DevOrigin %q to fail Validate()", origin)
		}
	}
}

func TestAmbientCloudLLMKeysRequireExplicitProviderOptIn(t *testing.T) {
	clearKeys := func() {
		for _, k := range []string{
			"VARROVOX_LLM_PROVIDER", "E2A_LLM_PROVIDER",
			"VARROVOX_LLM_API_KEY", "E2A_LLM_API_KEY",
			"ANTHROPIC_API_KEY", "OPENAI_API_KEY",
		} {
			t.Setenv(k, "")
		}
	}

	clearKeys()
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-ambient")
	t.Setenv("OPENAI_API_KEY", "sk-openai-ambient")
	cfg := Load()
	if cfg.LLMProvider != "" || cfg.LLMAPIKey != "" {
		t.Fatalf("expected ambient keys ignored by default, got provider=%q key=%q", cfg.LLMProvider, cfg.LLMAPIKey)
	}

	clearKeys()
	t.Setenv("VARROVOX_LLM_PROVIDER", "anthropic")
	t.Setenv("ANTHROPIC_API_KEY", "sk-ant-explicit")
	cfg = Load()
	if cfg.LLMProvider != "anthropic" || cfg.LLMAPIKey != "sk-ant-explicit" {
		t.Fatalf("expected explicit anthropic opt-in to load ANTHROPIC_API_KEY, got provider=%q key=%q", cfg.LLMProvider, cfg.LLMAPIKey)
	}

	clearKeys()
	t.Setenv("VARROVOX_LLM_PROVIDER", "openai")
	t.Setenv("OPENAI_API_KEY", "sk-openai-explicit")
	cfg = Load()
	if cfg.LLMProvider != "openai" || cfg.LLMAPIKey != "sk-openai-explicit" {
		t.Fatalf("expected explicit openai opt-in to load OPENAI_API_KEY, got provider=%q key=%q", cfg.LLMProvider, cfg.LLMAPIKey)
	}
}

func TestParseProxyPrefixUnmapsIPv4MappedIPv6(t *testing.T) {
	p, err := ParseProxyPrefix("::ffff:172.18.0.1")
	if err != nil {
		t.Fatalf("ParseProxyPrefix IPv4-mapped IPv6: %v", err)
	}
	if !p.Addr().Is4() || p.String() != "172.18.0.1/32" {
		t.Fatalf("expected unmapped IPv4 prefix 172.18.0.1/32, got %s", p.String())
	}
	cidr, err := ParseProxyPrefix("::ffff:172.18.0.0/112")
	if err != nil {
		t.Fatalf("ParseProxyPrefix IPv4-mapped CIDR: %v", err)
	}
	if !cidr.Addr().Is4() || cidr.String() != "172.18.0.0/16" {
		t.Fatalf("expected unmapped IPv4 CIDR 172.18.0.0/16, got %s", cidr.String())
	}
}

func TestDefaultAddrIsLoopback(t *testing.T) {
	t.Setenv("VARROVOX_ADDR", "")
	t.Setenv("E2A_ADDR", "")
	cfg := Load()
	if cfg.Addr != "127.0.0.1:8080" {
		t.Fatalf("default Addr = %q, want 127.0.0.1:8080", cfg.Addr)
	}
}

func TestValidatePublicURL(t *testing.T) {
	if err := (Config{AuthMode: "none", PublicURL: "https://books.example.com"}).Validate(); err != nil {
		t.Fatalf("valid PublicURL rejected: %v", err)
	}
	for _, bad := range []string{"ftp://books.example.com", "https://books.example.com/sub", "https://user:pass@books.example.com", "https://*.example.com"} {
		if err := (Config{AuthMode: "none", PublicURL: bad}).Validate(); err == nil {
			t.Fatalf("expected invalid PublicURL %q to fail Validate()", bad)
		}
	}
	if err := (Config{AuthMode: "none", SourceURL: "https://git.example.com/me/varrovox"}).Validate(); err != nil {
		t.Fatalf("valid SourceURL rejected: %v", err)
	}
	for _, bad := range []string{"javascript:alert(1)", "ftp://example.com/src", "https://user:pass@example.com/src"} {
		if err := (Config{AuthMode: "none", SourceURL: bad}).Validate(); err == nil {
			t.Fatalf("expected invalid SourceURL %q to fail Validate()", bad)
		}
	}
}
