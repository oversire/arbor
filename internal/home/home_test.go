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
