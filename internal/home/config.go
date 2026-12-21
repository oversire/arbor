package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Config is the content of <ARBOR_HOME>/config.json. A missing file gives the defaults.
type Config struct {
	EditMain     bool   `json:"edit_main"`
	HubIdle      string `json:"hub_idle,omitempty"`
	Port         int    `json:"port,omitempty"`
	ServeTailnet *bool  `json:"serve_tailnet,omitempty"`
	WorkerIdle   string `json:"worker_idle,omitempty"`
}

// Setting is one key of `config set` and one row of `config ls`.
type Setting struct {
	Key         string
	Default     string
	Description string
	value       func(Config) string
	set         func(*Config, string) error
}

// ConfigCache gives the config and reads the file again when it changes.
type ConfigCache struct {
	home  Home
	mu    sync.Mutex
	stamp stamp
	cfg   Config
}

// stamp tells when the config file changed. A missing file has the zero stamp.
type stamp struct {
	mtime time.Time
	size  int64
}

// ErrUnknownKey and ErrBadValue are the errors of Set.
var (
	ErrUnknownKey = errors.New("unknown config key")
	ErrBadValue   = errors.New("bad config value")
)

// Settings gives each setting of config.json. It is the one source for ConfigKeys, Set and `config ls`.
func Settings() []Setting {
	return []Setting{
		{
			Key: "edit_main", Default: "false", Description: "Let the UI edit the files of a main checkout",
			value: func(c Config) string { return strconv.FormatBool(c.EditMain) },
			set: func(c *Config, v string) error {
				b, err := parseBool(v)
				c.EditMain = b
				return err
			},
		},
		{
			Key: "hub_idle", Default: "0", Description: "Stop the hub after this idle time, for example 8h. 0: never",
			value: func(c Config) string {
				if c.HubIdle == "" {
					return "0"
				}
				return c.HubIdle
			},
			set: func(c *Config, v string) error {
				s, err := parseIdle(v)
				c.HubIdle = s
				return err
			},
		},
		{
			Key: "port", Default: "7691", Description: "Port of the hub. Applies at the next hub start",
			value: func(c Config) string {
				if c.Port == 0 {
					return "7691"
				}
				return strconv.Itoa(c.Port)
			},
			set: func(c *Config, v string) error {
				p, err := parsePort(v)
				c.Port = p
				return err
			},
		},
		{
			Key: "serve_tailnet", Default: "true", Description: "Serve on the tailnet when Tailscale is up. Only your own devices get access",
			value: func(c Config) string { return strconv.FormatBool(c.Tailnet()) },
			set: func(c *Config, v string) error {
				b, err := parseBool(v)
				c.ServeTailnet = &b
				return err
			},
		},
		{
			Key: "worker_idle", Default: "30m", Description: "Stop the worker of a workspace after this idle time. 0: never",
			value: func(c Config) string {
				if c.WorkerIdle == "" {
					return "30m"
				}
				return c.WorkerIdle
			},
			set: func(c *Config, v string) error {
				s, err := parseIdle(v)
				c.WorkerIdle = s
				return err
			},
		},
	}
}

// ConfigKeys gives the keys that `config set` knows.
func ConfigKeys() []string {
	var keys []string
	for _, s := range Settings() {
		keys = append(keys, s.Key)
	}
	return keys
}

// Tailnet tells if serve opens the tailnet listeners. A missing serve_tailnet gives true.
func (c Config) Tailnet() bool {
	return c.ServeTailnet == nil || *c.ServeTailnet
}

// HubPort gives the port of the hub. A zero port gives 7691.
func (c Config) HubPort() int {
	if c.Port == 0 {
		return 7691
	}
	return c.Port
}

// WorkerIdleTime gives the idle time of a worker. An empty or bad value gives 30m. Zero means never.
func (c Config) WorkerIdleTime() time.Duration {
	d, err := time.ParseDuration(c.WorkerIdle)
	if c.WorkerIdle == "" || err != nil || d < 0 {
		return 30 * time.Minute
	}
	return d
}

// HubIdleTime gives the idle time of the hub. An empty or bad value gives 0 (never).
func (c Config) HubIdleTime() time.Duration {
	d, err := time.ParseDuration(c.HubIdle)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

// Value gives the value of the setting in c, as text.
func (s Setting) Value(c Config) string {
	return s.value(c)
}

// ConfigFile gives the path of config.json.
func (h Home) ConfigFile() string {
	return filepath.Join(h.dir, "config.json")
}

// LoadConfig reads config.json. A missing file gives the defaults.
func (h Home) LoadConfig() (Config, error) {
	data, err := os.ReadFile(h.ConfigFile())
	if errors.Is(err, os.ErrNotExist) {
		return Config{}, nil
	}
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	var c Config
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("read %s: %w", h.ConfigFile(), err)
	}
	return c, nil
}

// SaveConfig writes config.json through a temp file and a rename.
func (h Home) SaveConfig(c Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	if err := h.writeFile(h.ConfigFile(), append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	return nil
}

// writeFile writes data to path with mode through a temp file and a rename.
func (h Home) writeFile(path string, data []byte, mode os.FileMode) error {
	if err := h.Ensure(); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(h.dir, "."+filepath.Base(path)+"-*.tmp")
	if err != nil {
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		return errors.Join(err, tmp.Close(), os.Remove(tmp.Name()))
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return errors.Join(err, os.Remove(tmp.Name()))
	}
	return nil
}

// NewConfigCache makes a cache. The first Get reads the file.
func (h Home) NewConfigCache() *ConfigCache {
	return &ConfigCache{home: h, stamp: stamp{size: -1}}
}

// Get gives the config. One stat tells if the file changed. A bad file keeps the last good config.
func (c *ConfigCache) Get() Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.statConfig()
	if now == c.stamp {
		return c.cfg
	}
	cfg, err := c.home.LoadConfig()
	if err == nil {
		c.cfg = cfg
	}
	c.stamp = now
	return c.cfg
}

// Set changes one key and saves the file. The next Get of each process sees it.
func (c *ConfigCache) Set(key, value string) (Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cfg, err := c.home.LoadConfig()
	if err != nil {
		return Config{}, err
	}
	i := slices.IndexFunc(Settings(), func(s Setting) bool { return s.Key == key })
	if i < 0 {
		return Config{}, fmt.Errorf("%w: %q", ErrUnknownKey, key)
	}
	if err := Settings()[i].set(&cfg, value); err != nil {
		return Config{}, fmt.Errorf("%s: %w", key, err)
	}
	if err := c.home.SaveConfig(cfg); err != nil {
		return Config{}, err
	}
	c.cfg, c.stamp = cfg, c.statConfig()
	return cfg, nil
}

func (c *ConfigCache) statConfig() stamp {
	info, err := os.Stat(c.home.ConfigFile())
	if err != nil {
		return stamp{}
	}
	return stamp{mtime: info.ModTime(), size: info.Size()}
}

func parseBool(v string) (bool, error) {
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%w: give true or false", ErrBadValue)
	}
	return b, nil
}

func parsePort(v string) (int, error) {
	p, err := strconv.Atoi(v)
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("%w: give a port from 1 to 65535", ErrBadValue)
	}
	return p, nil
}

func parseIdle(v string) (string, error) {
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return "", fmt.Errorf("%w: give a duration, for example 30m or 8h, or 0", ErrBadValue)
	}
	return v, nil
}
