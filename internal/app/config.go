package app

import (
	"bytes"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type Config struct {
	Airflow AirflowConfig `yaml:"airflow"`
	// Servers are alternatives to Airflow, chosen by name at start.
	Servers map[string]AirflowConfig `yaml:"servers"`
	Server  string                   `yaml:"-"` // the chosen one; empty for Airflow
	UI      UIConfig                 `yaml:"ui"`
	Cache   CacheConfig              `yaml:"cache"`
}

type AirflowConfig struct {
	BaseURL string     `yaml:"base_url"`
	Timeout string     `yaml:"timeout"`
	Auth    AuthConfig `yaml:"auth"`
	// ReadOnly keeps the client from changing anything.
	ReadOnly bool `yaml:"read_only"`
}

type AuthConfig struct {
	Type     string `yaml:"type"` // "basic" or "token"
	Username string `yaml:"username"`
	Password string `yaml:"password"`
	Token    string `yaml:"token"`
}

type CacheConfig struct {
	Enabled          bool   `yaml:"enabled"`
	Path             string `yaml:"path"`
	Retention        string `yaml:"retention"`
	WriteBuffer      int    `yaml:"write_buffer"`
	FallbackToMemory bool   `yaml:"fallback_to_memory"`
}

type UIConfig struct {
	RefreshIntervals RefreshIntervals `yaml:"refresh_intervals"`
	// RollupWindow is the lookback window for the cluster KPI bar and per-DAG
	// cluster KPI rollup. Parsed by ParseDuration (Go duration; max unit "h", so
	// 7 days = "168h").
	RollupWindow string `yaml:"rollup_window"`
	// Bell rings the terminal when a run the user opened or started has ended.
	Bell bool `yaml:"bell"`
}

type RefreshIntervals struct {
	DAGs   string `yaml:"dags"`
	Runs   string `yaml:"runs"`
	Tasks  string `yaml:"tasks"`
	Logs   string `yaml:"logs"`
	Health string `yaml:"health"`
	Pools  string `yaml:"pools"`
}

func DefaultConfig() Config {
	return Config{
		Airflow: AirflowConfig{
			BaseURL: "http://localhost:8080",
			Timeout: "30s",
			Auth: AuthConfig{
				Type: "basic",
			},
		},
		UI: UIConfig{
			RefreshIntervals: RefreshIntervals{
				DAGs:   "5s",
				Runs:   "3s",
				Tasks:  "2s",
				Logs:   "1s",
				Health: "10s",
				Pools:  "10s",
			},
			RollupWindow: "168h", // 7 days
			Bell:         true,
		},
		Cache: CacheConfig{
			Enabled:          true,
			Path:             "~/.cache/lazyflow/cache.db",
			Retention:        "720h", // 30 days
			WriteBuffer:      256,
			FallbackToMemory: true,
		},
	}
}

// LoadConfig applies the config files in order, each over the one before, then the
// environment variables. With the name of a server, that one is used exactly as written
// in the last file that has it: variables left over from another server must not
// redirect it.
func LoadConfig(server string) (Config, error) {
	cfg := DefaultConfig()

	chosenBy := "" // the file that set the base_url
	for _, p := range configPaths() {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var file struct {
			Airflow struct {
				BaseURL string      `yaml:"base_url"`
				Auth    *AuthConfig `yaml:"auth"`
			} `yaml:"airflow"`
		}
		if err := yaml.Unmarshal(data, &file); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", p, err)
		}
		// Credentials are only for the server they were written for.
		baseURL, hasAuth := file.Airflow.BaseURL, file.Airflow.Auth != nil
		if hasAuth && baseURL == "" && chosenBy != "" {
			return cfg, fmt.Errorf("config %s: set airflow.base_url next to airflow.auth, or its credentials would go to the server in %s", p, chosenBy)
		}
		if hasAuth || (baseURL != "" && baseURL != cfg.Airflow.BaseURL) {
			cfg.Airflow.Auth = DefaultConfig().Airflow.Auth
		}
		if baseURL != "" {
			chosenBy = p
		}
		servers := cfg.Servers
		if err := yaml.Unmarshal(data, &cfg); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", p, err)
		}
		if cfg.Servers == nil { // an empty servers key
			cfg.Servers = servers
		}
		if err := checkServers(data); err != nil {
			return cfg, fmt.Errorf("parse config %s: servers: %w", p, err)
		}
	}

	if server != "" {
		return cfg.withServer(server)
	}

	// Environment variable overrides
	if v := os.Getenv("AIRFLOW_BASE_URL"); v != "" {
		cfg.Airflow.BaseURL = v
	}
	if v := os.Getenv("AIRFLOW_USERNAME"); v != "" {
		cfg.Airflow.Auth.Username = v
	}
	if v := os.Getenv("AIRFLOW_PASSWORD"); v != "" {
		cfg.Airflow.Auth.Password = v
	}
	if v := os.Getenv("AIRFLOW_TOKEN"); v != "" {
		cfg.Airflow.Auth.Token = v
		cfg.Airflow.Auth.Type = "token"
	}

	return cfg, nil
}

// checkServers refuses settings it does not know: a misspelt read_only would
// otherwise leave the server open to changes.
func checkServers(data []byte) error {
	var file struct {
		Servers map[string]any `yaml:"servers"`
	}
	if err := yaml.Unmarshal(data, &file); err != nil || len(file.Servers) == 0 {
		return err
	}
	section, err := yaml.Marshal(file.Servers)
	if err != nil {
		return err
	}
	decoder := yaml.NewDecoder(bytes.NewReader(section))
	decoder.KnownFields(true)
	var servers map[string]AirflowConfig
	return decoder.Decode(&servers)
}

func (cfg Config) withServer(name string) (Config, error) {
	server, ok := cfg.Servers[name]
	if !ok {
		names := slices.Sorted(maps.Keys(cfg.Servers))
		if len(names) == 0 {
			return cfg, fmt.Errorf("no server %q: the config file has no servers section", name)
		}
		return cfg, fmt.Errorf("no server %q: choose from %s", name, strings.Join(names, ", "))
	}
	if server.BaseURL == "" {
		return cfg, fmt.Errorf("server %q has no base_url", name)
	}
	if server.Timeout == "" {
		server.Timeout = cfg.Airflow.Timeout
	}
	cfg.Airflow, cfg.Server = server, name
	// The cache knows DAGs by id only, and servers often share those.
	ext := filepath.Ext(cfg.Cache.Path)
	cfg.Cache.Path = strings.TrimSuffix(cfg.Cache.Path, ext) + "-" + url.PathEscape(name) + ext
	return cfg, nil
}

func configPaths() []string {
	var paths []string

	// ./configs/default.yaml (project local)
	paths = append(paths, "configs/default.yaml")

	// ~/.config/lazyflow/config.yaml
	if home, err := os.UserHomeDir(); err == nil {
		paths = append(paths, filepath.Join(home, ".config", "lazyflow", "config.yaml"))
	}

	return paths
}

// ParseDuration parses a duration string, returning a fallback on error.
func ParseDuration(s string, fallback time.Duration) time.Duration {
	d, err := time.ParseDuration(s)
	if err != nil {
		return fallback
	}
	return d
}
