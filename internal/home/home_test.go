package home_test

import (
	"os"
	"path/filepath"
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
