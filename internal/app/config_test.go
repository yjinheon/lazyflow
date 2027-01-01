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

// writeUserConfig adds a user config to the directory of writeConfig.
func writeUserConfig(t *testing.T, text string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), ".config", "lazyflow")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func clearAirflowEnv(t *testing.T) {
	t.Helper()
	for _, name := range []string{"AIRFLOW_BASE_URL", "AIRFLOW_USERNAME", "AIRFLOW_PASSWORD", "AIRFLOW_TOKEN"} {
		t.Setenv(name, "")
	}
}

func TestLoadConfigUserOverridesProject(t *testing.T) {
	clearAirflowEnv(t)
	writeConfig(t, `
airflow: {base_url: http://project, timeout: 15s, auth: {username: project, password: projectpw}}
servers:
  prod: {base_url: http://prod, timeout: 9s, auth: {username: viewer, password: prodpw}}
  test: {base_url: http://test}
ui: {rollup_window: 24h, bell: false}
`)
	writeUserConfig(t, `
airflow: {base_url: http://user, auth: {username: me, password: mypw}}
servers:
  prod: {base_url: http://prod2, auth: {username: admin}}
ui: {refresh_intervals: {tasks: 9s}}
`)

	cfg, err := LoadConfig("")
	if err != nil {
		t.Fatal(err)
	}
	if a := cfg.Airflow; a.BaseURL != "http://user" || a.Auth.Username != "me" || a.Auth.Password != "mypw" {
		t.Errorf("the user config does not win: %+v", a)
	}
	if cfg.Airflow.Timeout != "15s" || cfg.UI.RollupWindow != "24h" || cfg.UI.Bell {
		t.Errorf("project settings the user config leaves out are lost: %+v %+v", cfg.Airflow, cfg.UI)
	}
	if r := cfg.UI.RefreshIntervals; r.Tasks != "9s" || r.DAGs != "5s" {
		t.Errorf("refresh intervals: %+v", r)
	}

	if cfg, err = LoadConfig("prod"); err != nil {
		t.Fatal(err)
	}
	if a := cfg.Airflow; a.BaseURL != "http://prod2" || a.Auth != (AuthConfig{Username: "admin"}) {
		t.Errorf("a server in both files is mixed: %+v", a)
	}
	if cfg, err = LoadConfig("test"); err != nil || cfg.Airflow.BaseURL != "http://test" {
		t.Errorf("a server of the project file only: %+v %v", cfg.Airflow, err)
	}

	t.Setenv("AIRFLOW_BASE_URL", "http://env")
	if cfg, err = LoadConfig(""); err != nil || cfg.Airflow.BaseURL != "http://env" {
		t.Errorf("the environment does not win: %+v %v", cfg.Airflow, err)
	}
	writeUserConfig(t, "airflow: [")
	if _, err = LoadConfig(""); err == nil || !strings.Contains(err.Error(), "config.yaml") {
		t.Errorf("a broken user config: %v", err)
	}
}

// Credentials belong to the server they were written for.
func TestLoadConfigKeepsCredentialsFromAnotherServer(t *testing.T) {
	const (
		token  = "airflow: {base_url: http://project, auth: {type: token, username: u, password: p, token: secret}}"
		server = "airflow: {base_url: http://project}"
	)
	projectAuth := AuthConfig{Type: "token", Username: "u", Password: "p", Token: "secret"}
	for _, c := range []struct {
		project, user string
		want          AuthConfig
		refused       bool
	}{
		{project: token, user: "airflow: {base_url: http://user}", want: AuthConfig{Type: "basic"}},
		{project: token, user: "airflow: {base_url: http://user, auth: {username: me}}", want: AuthConfig{Type: "basic", Username: "me"}},
		{project: token, user: "airflow: {base_url: http://project}", want: projectAuth},
		{project: token, user: "ui: {bell: false}", want: projectAuth},
		// The client prefers a token, so the user's name must not be joined by one.
		{project: token, user: "airflow: {base_url: http://project, auth: {username: me, password: pw}}", want: AuthConfig{Type: "basic", Username: "me", Password: "pw"}},
		// Whose server is this password for?
		{project: server, user: "airflow: {auth: {username: me, password: pw}}", refused: true},
		{project: token, user: "airflow: {auth: {token: mine}}", refused: true},
		{project: "ui: {bell: false}", user: "airflow: {auth: {username: me}}", want: AuthConfig{Type: "basic", Username: "me"}},
	} {
		clearAirflowEnv(t)
		writeConfig(t, c.project)
		writeUserConfig(t, c.user)
		cfg, err := LoadConfig("")
		if c.refused {
			if err == nil || !strings.Contains(err.Error(), "base_url") {
				t.Errorf("%s over %s: auth %+v, error %v", c.user, c.project, cfg.Airflow.Auth, err)
			}
			continue
		}
		if err != nil || cfg.Airflow.Auth != c.want {
			t.Errorf("%s over %s: auth %+v (%v), want %+v", c.user, c.project, cfg.Airflow.Auth, err, c.want)
		}
	}
}

// A servers key with all its entries commented out contains nothing to change.
func TestLoadConfigEmptyServersKeepsTheProjectOnes(t *testing.T) {
	clearAirflowEnv(t)
	writeConfig(t, twoServers)
	writeUserConfig(t, "servers:\n  # prod: {base_url: http://mine}\n")
	if cfg, err := LoadConfig("prod"); err != nil || cfg.Airflow.BaseURL != "http://prod" {
		t.Errorf("%+v %v", cfg.Airflow, err)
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
