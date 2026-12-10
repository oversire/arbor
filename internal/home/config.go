package home

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Config is the content of <ARBOR_HOME>/config.json. A missing file gives the defaults.
type Config struct {
	EditMain bool `json:"edit_main"`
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

// ConfigKeys gives the keys that `config set` knows.
func ConfigKeys() []string {
	return []string{"edit_main"}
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
	if err := h.Ensure(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	tmp, err := os.CreateTemp(h.dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("write config: %w", err)
	}
	_, werr := tmp.Write(append(data, '\n'))
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		return errors.Join(fmt.Errorf("write config: %w", err), os.Remove(tmp.Name()))
	}
	if err := os.Rename(tmp.Name(), h.ConfigFile()); err != nil {
		return errors.Join(fmt.Errorf("write config: %w", err), os.Remove(tmp.Name()))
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
	switch key {
	case "edit_main":
		b, perr := strconv.ParseBool(value)
		if perr != nil {
			return Config{}, fmt.Errorf("%w: %s must be true or false", ErrBadValue, key)
		}
		cfg.EditMain = b
	default:
		return Config{}, fmt.Errorf("%w: %q", ErrUnknownKey, key)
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
