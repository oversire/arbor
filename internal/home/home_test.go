package home_test

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oversire/arbor/internal/home"
)

func TestHomeNew(t *testing.T) {
	t.Parallel()
	tmp := t.TempDir()
	tests := []struct {
		name    string
		env     map[string]string
		want    string
		wantErr bool
	}{
		{"ARBOR_HOME", map[string]string{"ARBOR_HOME": tmp, "HOME": "/h"}, tmp, false},
		{"HOME", map[string]string{"HOME": "/h"}, "/h/.config/arbor", false},
		{"relative", map[string]string{"ARBOR_HOME": "rel"}, "", true},
		{"nothing", map[string]string{}, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, err := home.New(func(k string) string { return tc.env[k] })
			if (err != nil) != tc.wantErr {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if h.Dir() != tc.want {
				t.Errorf("Dir = %q, want %q", h.Dir(), tc.want)
			}
		})
	}
}

func TestHomeCacheDir(t *testing.T) {
	t.Parallel()
	def := "/h/.cache/arbor"
	if runtime.GOOS == "darwin" {
		def = "/h/Library/Caches/arbor"
	}
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"ARBOR_HOME", map[string]string{"ARBOR_HOME": "/a", "HOME": "/h", "XDG_CACHE_HOME": "/x"}, "/a/cache"},
		{"XDG absolute", map[string]string{"HOME": "/h", "XDG_CACHE_HOME": "/x"}, "/x/arbor"},
		{"XDG relative", map[string]string{"HOME": "/h", "XDG_CACHE_HOME": "x"}, def},
		{"default", map[string]string{"HOME": "/h"}, def},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, err := home.New(func(k string) string { return tc.env[k] })
			if err != nil {
				t.Fatal(err)
			}
			if h.CacheDir() != tc.want {
				t.Errorf("CacheDir = %q, want %q", h.CacheDir(), tc.want)
			}
			if want := filepath.Join(tc.want, "lib"); h.LibDir() != want {
				t.Errorf("LibDir = %q, want %q", h.LibDir(), want)
			}
		})
	}
}

func TestEnsure(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "a", "b")
	h, err := home.New(func(string) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("New made the folder")
	}
	if err := h.Ensure(); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Errorf("Ensure did not make the folder: %v", err)
	}
}

func TestSettingsCoverConfig(t *testing.T) {
	t.Parallel()
	var keys []string
	for _, s := range home.Settings() {
		keys = append(keys, s.Key)
		if s.Default == "" || s.Description == "" || s.Value(home.Config{}) != s.Default {
			t.Errorf("setting %s: default %q, value %q, description %q", s.Key, s.Default, s.Value(home.Config{}), s.Description)
		}
	}
	typ := reflect.TypeFor[home.Config]()
	var fields []string
	for f := range typ.Fields() {
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		fields = append(fields, name)
	}
	if !slices.Equal(keys, fields) || !slices.Equal(keys, home.ConfigKeys()) {
		t.Errorf("settings %v, Config fields %v, ConfigKeys %v", keys, fields, home.ConfigKeys())
	}
}

func TestConfigServeTailnet(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h, err := home.New(func(string) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	cache := h.NewConfigCache()
	if !cache.Get().Tailnet() {
		t.Error("a missing serve_tailnet gives false")
	}
	if err := os.WriteFile(h.ConfigFile(), []byte(`{"edit_main": true}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if c := cache.Get(); !c.EditMain || !c.Tailnet() {
		t.Errorf("file with no serve_tailnet: %+v", c)
	}
	cfg, err := cache.Set("serve_tailnet", "false")
	if err != nil || cfg.Tailnet() || !cfg.EditMain {
		t.Fatalf("Set = %+v, %v", cfg, err)
	}
	data, err := os.ReadFile(h.ConfigFile())
	if err != nil || !strings.Contains(string(data), `"serve_tailnet": false`) {
		t.Errorf("file = %s, %v", data, err)
	}
	if _, err := cache.Set("serve_tailnet", "maybe"); !errors.Is(err, home.ErrBadValue) {
		t.Errorf("bad value: %v", err)
	}
	if _, err := cache.Set("nope", "true"); !errors.Is(err, home.ErrUnknownKey) {
		t.Errorf("unknown key: %v", err)
	}
	if cache.Get().Tailnet() {
		t.Error("a failed Set changed the config")
	}
}

func TestHomePaths(t *testing.T) {
	t.Parallel()
	h, err := home.New(func(k string) string {
		if k == "ARBOR_HOME" {
			return "/a"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ got, want string }{
		{h.ServerLock(), "/a/server.lock"},
		{h.ServerJSON(), "/a/server.json"},
		{h.ServerLog(), "/a/server.log"},
		{h.WorkspacesFile(), "/a/workspaces.json"},
		{h.RunDir(), "/a/run"},
	} {
		if tc.got != tc.want {
			t.Errorf("path = %q, want %q", tc.got, tc.want)
		}
	}
}

func TestWorkspaceID(t *testing.T) {
	t.Parallel()
	a := home.WorkspaceID("/a")
	if a != home.WorkspaceID("/a/") {
		t.Errorf("ids of /a and /a/ differ: %q, %q", a, home.WorkspaceID("/a/"))
	}
	if a == home.WorkspaceID("/b") {
		t.Errorf("ids of /a and /b are equal: %q", a)
	}
	if len(a) != 16 || strings.Trim(a, "0123456789abcdef") != "" {
		t.Errorf("id %q is not 16 hex characters", a)
	}
}

func TestSocketPath(t *testing.T) {
	t.Parallel()
	short, err := home.New(func(k string) string {
		if k == "ARBOR_HOME" {
			return "/a"
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := short.Socket("/r")
	if err != nil || got != "/a/run/"+home.WorkspaceID("/r")+".sock" {
		t.Errorf("Socket = %q, %v", got, err)
	}
	long, err := home.New(func(k string) string {
		if k == "ARBOR_HOME" {
			return "/" + strings.Repeat("a", 99)
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := long.Socket("/r"); !errors.Is(err, home.ErrSocketPath) {
		t.Errorf("long path err = %v, want ErrSocketPath", err)
	}
}

func TestConfigHubKeys(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	h, err := home.New(func(string) string { return dir })
	if err != nil {
		t.Fatal(err)
	}
	cache := h.NewConfigCache()
	tests := []struct {
		key, value string
		wantErr    bool
	}{
		{"port", "7692", false},
		{"port", "0", true},
		{"port", "70000", true},
		{"port", "x", true},
		{"worker_idle", "45m", false},
		{"worker_idle", "0", false},
		{"worker_idle", "-1m", true},
		{"worker_idle", "soon", true},
		{"hub_idle", "0", false},
		{"hub_idle", "8h", false},
	}
	for _, tc := range tests {
		_, err := cache.Set(tc.key, tc.value)
		if (err != nil) != tc.wantErr || (tc.wantErr && !errors.Is(err, home.ErrBadValue)) {
			t.Errorf("Set(%s, %s) = %v, wantErr %v", tc.key, tc.value, err, tc.wantErr)
		}
	}
}

func TestConfigHubDefaults(t *testing.T) {
	t.Parallel()
	var c home.Config
	if c.HubPort() != 7691 || c.WorkerIdleTime() != 30*time.Minute || c.HubIdleTime() != 0 {
		t.Errorf("defaults = %d, %v, %v", c.HubPort(), c.WorkerIdleTime(), c.HubIdleTime())
	}
	if got := (home.Config{WorkerIdle: "0"}).WorkerIdleTime(); got != 0 {
		t.Errorf("worker_idle 0 = %v, want 0", got)
	}
}

func TestSettingsOrder(t *testing.T) {
	t.Parallel()
	want := []string{"edit_main", "hub_idle", "port", "serve_tailnet", "worker_idle"}
	if got := home.ConfigKeys(); !slices.Equal(got, want) {
		t.Errorf("ConfigKeys = %v, want %v", got, want)
	}
	desc := map[string]string{
		"hub_idle":    "Stop the hub after this idle time, for example 8h. 0: never",
		"port":        "Port of the hub. Applies at the next hub start",
		"worker_idle": "Stop the worker of a workspace after this idle time. 0: never",
	}
	for _, s := range home.Settings() {
		if d, ok := desc[s.Key]; ok && s.Description != d {
			t.Errorf("%s description = %q, want %q", s.Key, s.Description, d)
		}
	}
}
