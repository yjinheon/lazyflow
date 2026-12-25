package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, text string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Chdir(dir)
	if err := os.MkdirAll(filepath.Join(dir, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "configs", "default.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

const twoServers = `
airflow:
  base_url: http://dev
  timeout: 7s
  auth: {username: dev, password: devpw}
servers:
  prod: {base_url: http://prod, read_only: true, auth: {username: viewer, password: prodpw}}
  a/b: {base_url: http://odd}
  empty: {read_only: true}
`

func TestLoadConfigServer(t *testing.T) {
	writeConfig(t, twoServers)
	t.Setenv("AIRFLOW_BASE_URL", "http://env")
	t.Setenv("AIRFLOW_USERNAME", "env")
	t.Setenv("AIRFLOW_TOKEN", "envtoken")

	cfg, err := LoadConfig("")
	if err != nil || cfg.Airflow.BaseURL != "http://env" || cfg.Airflow.Auth.Token != "envtoken" || cfg.Airflow.ReadOnly {
		t.Errorf("default server: %+v %v", cfg.Airflow, err)
	}
	home := cfg.Cache.Path

	cfg, err = LoadConfig("prod")
	if err != nil {
		t.Fatal(err)
	}
	if a := cfg.Airflow; a.BaseURL != "http://prod" || a.Auth != (AuthConfig{Username: "viewer", Password: "prodpw"}) || !a.ReadOnly || a.Timeout != "7s" {
		t.Errorf("prod is mixed with other settings: %+v", a)
	}
	if cfg.Server != "prod" || cfg.Cache.Path == home || filepath.Dir(cfg.Cache.Path) != filepath.Dir(home) {
		t.Errorf("server %q caches in %s", cfg.Server, cfg.Cache.Path)
	}
	if cfg, err = LoadConfig("a/b"); err != nil || filepath.Dir(cfg.Cache.Path) != filepath.Dir(home) {
		t.Errorf("a/b caches in %s (%v)", cfg.Cache.Path, err)
	}
	if _, err = LoadConfig("prd"); err == nil || !strings.Contains(err.Error(), "a/b, empty, prod") {
		t.Errorf("unknown server: %v", err)
	}
	if _, err = LoadConfig("empty"); err == nil {
		t.Error("a server without a base_url was accepted")
	}
	writeConfig(t, "airflow: {base_url: http://dev}")
	if _, err = LoadConfig("prod"); err == nil || !strings.Contains(err.Error(), "no servers section") {
		t.Errorf("no servers: %v", err)
	}
}

func TestLoadConfigChecksServers(t *testing.T) {
	for text, bad := range map[string]bool{
		"servers: {prod: {base_url: http://p, readonly: true}}":                                            true,
		"servers: {prod: {base_url: http://p, auth: {user: x}}}":                                           true,
		"x: &a {username: u, password: 1234}\nservers: {prod: {base_url: http://p, auth: *a}}":             false,
		"airflow: {base_url: http://a, old_setting: 1}\nui: {theme: dark}\nservers: {prod: {base_url: p}}": false,
	} {
		writeConfig(t, text)
		if _, err := LoadConfig(""); (err != nil) != bad {
			t.Errorf("%s: err=%v, want an error: %v", text, err, bad)
		}
	}
}
