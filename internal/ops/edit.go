package ops

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/oversire/arbor/internal/files"
	"github.com/oversire/arbor/internal/home"
	"github.com/oversire/arbor/internal/scan"
)

// FileWritten is the output of `file write`.
type FileWritten struct {
	Worktree  string    `json:"worktree"`
	Path      string    `json:"path"`
	Revision  string    `json:"revision"`
	Bytes     int       `json:"bytes"`
	WrittenAt time.Time `json:"written_at"`
}

// ConfigResult is the output of `config get` and `config set`. File is the path of config.json.
type ConfigResult struct {
	home.Config
	File string `json:"file"`
}

// ConfigRow is one setting in the output of `config ls`.
type ConfigRow struct {
	Key         string `json:"key"`
	Value       string `json:"value"`
	Default     string `json:"default"`
	Description string `json:"description"`
}

// ConfigList is the output of `config ls`.
type ConfigList []ConfigRow

// editor runs the ops that change a file or the config.
type editor struct {
	f     *finder
	cache *home.ConfigCache
	home  home.Home
}

// EditOps gives the ops of the light edit and of the settings: `file write`, `config get`, `config ls` and `config set`.
func EditOps(sc *scan.Service, fs *files.Service, h home.Home, cache *home.ConfigCache) []Op {
	e := &editor{f: &finder{sc: sc, fs: fs, log: slog.Default().With("source", "ops")}, cache: cache, home: h}
	return []Op{
		{
			Name: "file write", Summary: "Replace the text of a file, if it did not change since you read it", Kind: Write,
			Method: http.MethodPost, Path: "/v1/file/write",
			Args: []Arg{
				{Name: "worktree", Type: TypeWorktree, Positional: true, Required: true, Help: "worktree id or path"},
				{Name: "path", Type: TypeString, Positional: true, Required: true, Help: "file path below the worktree"},
				{Name: "if_match", Type: TypeString, Required: true, Help: "the revision that you read, a different one gives a conflict"},
				{Name: "content", Type: TypeText, Required: true, Help: "the new text, or - to read stdin"},
			},
			Run: e.write,
		},
		{
			Name: "config get", Summary: "Show the settings of Arbor", Kind: Read, Scope: ScopeHub, Method: http.MethodGet, Path: "/v1/config",
			Run: func(context.Context, Input) (any, error) {
				return ConfigResult{Config: e.cache.Get(), File: e.home.ConfigFile()}, nil
			},
		},
		{
			Name: "config ls", Summary: "List the settings of Arbor with the defaults", Kind: Read, Scope: ScopeHub, Method: http.MethodGet, Path: "/v1/config/ls",
			Run: func(context.Context, Input) (any, error) {
				cfg := e.cache.Get()
				list := ConfigList{}
				for _, s := range home.Settings() {
					list = append(list, ConfigRow{Key: s.Key, Value: s.Value(cfg), Default: s.Default, Description: s.Description})
				}
				return list, nil
			},
		},
		{
			Name: "config set", Summary: "Change one setting of Arbor", Kind: Write, Scope: ScopeHub, Method: http.MethodPost, Path: "/v1/config/set",
			Args: []Arg{
				{Name: "key", Type: TypeString, Positional: true, Required: true, Enum: home.ConfigKeys(), Help: "setting name"},
				{Name: "value", Type: TypeString, Positional: true, Required: true, Help: "the new value"},
			},
			Run: func(_ context.Context, in Input) (any, error) {
				cfg, err := e.cache.Set(in.String("key"), in.String("value"))
				if err != nil {
					return nil, findErr(err)
				}
				return ConfigResult{Config: cfg, File: e.home.ConfigFile()}, nil
			},
		},
	}
}

func (e *editor) write(ctx context.Context, in Input) (any, error) {
	t, err := e.f.target(ctx, in.String("worktree"), "")
	if err != nil {
		return nil, err
	}
	res, err := e.f.fs.Write(ctx, files.WriteRequest{
		C: t.checkout, Worktree: t.wt.ID, Path: in.String("path"), IfMatch: in.String("if_match"), Content: []byte(in.String("content")),
	})
	if err != nil {
		return nil, findErr(err)
	}
	return FileWritten{Worktree: t.wt.ID, Path: res.Path, Revision: res.Revision, Bytes: res.Bytes, WrittenAt: res.WrittenAt}, nil
}

// Text prints the saved path, the size and the new revision.
func (r FileWritten) Text() string {
	return fmt.Sprintf("wrote %s (%d bytes)\nrevision %s", r.Path, r.Bytes, r.Revision)
}

// Text prints one line for each setting, then the file.
func (r ConfigResult) Text() string {
	var b strings.Builder
	for _, s := range home.Settings() {
		fmt.Fprintf(&b, "%s %s\n", s.Key, s.Value(r.Config))
	}
	b.WriteString("file " + r.File)
	return b.String()
}

// Text prints an aligned table: key, value, default and description.
func (l ConfigList) Text() string {
	head := ConfigRow{Key: "KEY", Value: "VALUE", Default: "DEFAULT", Description: "DESCRIPTION"}
	rows := append(ConfigList{head}, l...)
	return table(len(rows), func(i int) []string {
		return []string{rows[i].Key, rows[i].Value, rows[i].Default, rows[i].Description}
	})
}
