package script

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/oversire/arbor/codemap"
)

// maxExtends is the depth limit of an extends chain.
const maxExtends = 3

// tsconfigCache keeps the parsed tsconfig.json and jsconfig.json files by path and hash.
// One Script lives across builds and trees, so the hash keeps an old config out.
type tsconfigCache struct {
	mu    sync.Mutex
	items map[string]*tsconfig
}

// tsconfig is the part of one config file that the alias lookup reads. dir is the folder of the file.
type tsconfig struct {
	hash    string
	dir     string
	extends []string
	baseURL *string
	paths   map[string][]string
}

// aliasResolver maps a bare import specifier to the base paths in the repo. A nil resolver maps nothing.
// paths are relative to baseURL when it is set, else to pathsDir.
type aliasResolver struct {
	baseURL  string
	hasBase  bool
	pathsDir string
	patterns []string
	paths    map[string][]string
}

// resolver gives the alias resolver of a file: the nearest config above the file and its extends chain.
// configs holds the Global files of the tree. Only ctx or a read error that is not ErrNotFound gives an error.
func (c *tsconfigCache) resolver(ctx context.Context, t codemap.Tree, configs map[string]codemap.TreeFile, file string) (*aliasResolver, error) {
	if len(configs) == 0 {
		return nil, nil
	}
	var near string
	for dir := path.Dir(file); near == ""; dir = path.Dir(dir) {
		for _, name := range []string{"tsconfig.json", "jsconfig.json"} {
			if _, ok := configs[path.Join(dir, name)]; ok && near == "" {
				near = path.Join(dir, name)
			}
		}
		if dir == "." {
			break
		}
	}
	if near == "" {
		return nil, nil
	}
	chain, err := c.chain(ctx, t, configs, near)
	if err != nil {
		return nil, err
	}
	res := &aliasResolver{}
	for _, cfg := range chain {
		if cfg.baseURL != nil {
			res.baseURL, res.hasBase = path.Join(cfg.dir, *cfg.baseURL), true
		}
		if cfg.paths != nil {
			res.paths, res.pathsDir = cfg.paths, cfg.dir
		}
	}
	for p := range res.paths {
		res.patterns = append(res.patterns, p)
	}
	slices.Sort(res.patterns)
	return res, nil
}

// chain loads a config and the configs that it extends, the base first. It follows only relative extends to
// Global files, at most maxExtends levels.
func (c *tsconfigCache) chain(ctx context.Context, t codemap.Tree, configs map[string]codemap.TreeFile, p string) ([]*tsconfig, error) {
	var out []*tsconfig
	var visit func(p string, depth int) error
	visit = func(p string, depth int) error {
		cfg, err := c.load(ctx, t, configs[p])
		if err != nil || cfg == nil {
			return err
		}
		if depth < maxExtends {
			for _, ext := range cfg.extends {
				if !strings.HasPrefix(ext, "./") && !strings.HasPrefix(ext, "../") {
					continue
				}
				target := path.Join(cfg.dir, ext)
				if path.Ext(target) != ".json" {
					target += ".json"
				}
				if _, ok := configs[target]; ok && target != p {
					if err := visit(target, depth+1); err != nil {
						return err
					}
				}
			}
		}
		out = append(out, cfg)
		return nil
	}
	return out, visit(p, 0)
}

// load reads and parses a config, or gives it from the cache. A config that does not parse gives nil.
func (c *tsconfigCache) load(ctx context.Context, t codemap.Tree, f codemap.TreeFile) (*tsconfig, error) {
	c.mu.Lock()
	cfg, ok := c.items[f.Path]
	c.mu.Unlock()
	if ok && cfg.hash == f.Hash {
		return cfg, nil
	}
	b, err := t.Read(ctx, f.Path)
	if errors.Is(err, codemap.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", f.Path, err)
	}
	var raw struct {
		Extends         json.RawMessage `json:"extends"`
		CompilerOptions struct {
			BaseURL *string             `json:"baseUrl"`
			Paths   map[string][]string `json:"paths"`
		} `json:"compilerOptions"`
	}
	cfg = &tsconfig{hash: f.Hash, dir: path.Dir(f.Path)}
	if json.Unmarshal(jsonc(b), &raw) == nil {
		cfg.baseURL, cfg.paths = raw.CompilerOptions.BaseURL, raw.CompilerOptions.Paths
		var one string
		if json.Unmarshal(raw.Extends, &one) == nil {
			cfg.extends = []string{one}
		} else if json.Unmarshal(raw.Extends, &cfg.extends) != nil {
			cfg.extends = nil
		}
	}
	c.mu.Lock()
	c.items[f.Path] = cfg
	c.mu.Unlock()
	return cfg, nil
}

// resolve gives the base paths of a bare specifier: the targets of the best paths pattern, then baseUrl.
// A target outside the repo is dropped.
func (a *aliasResolver) resolve(spec string) []string {
	if a == nil {
		return nil
	}
	var out []string
	best, bestScore, star := "", -1, ""
	for _, p := range a.patterns {
		prefix, suffix, wild := strings.Cut(p, "*")
		switch {
		case !wild && p == spec:
			best, bestScore, star = p, len(spec)+1, ""
		case wild && len(prefix) > bestScore && len(spec) >= len(prefix)+len(suffix) &&
			strings.HasPrefix(spec, prefix) && strings.HasSuffix(spec, suffix):
			best, bestScore, star = p, len(prefix), spec[len(prefix):len(spec)-len(suffix)]
		}
	}
	base := a.pathsDir
	if a.hasBase {
		base = a.baseURL
	}
	if bestScore >= 0 {
		for _, target := range a.paths[best] {
			out = append(out, path.Join(base, strings.Replace(target, "*", star, 1)))
		}
	}
	if a.hasBase {
		out = append(out, path.Join(a.baseURL, spec))
	}
	return slices.DeleteFunc(out, func(p string) bool { return p == ".." || strings.HasPrefix(p, "../") })
}

// jsonc removes the comments and the trailing commas of JSON with comments, so that encoding/json reads it.
func jsonc(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		switch ch := b[i]; {
		case ch == '"':
			end := stringEnd(b, i)
			out = append(out, b[i:end]...)
			i = end - 1
		case ch == '/' && i+1 < len(b) && (b[i+1] == '/' || b[i+1] == '*'):
			end := commentEnd(b, i)
			if end < 0 {
				return out
			}
			i = end - 1
		case ch == '}' || ch == ']':
			if k := len(bytes.TrimRight(out, " \t\r\n")) - 1; k >= 0 && out[k] == ',' {
				out = append(out[:k], out[k+1:]...)
			}
			out = append(out, ch)
		default:
			out = append(out, ch)
		}
	}
	return out
}

// commentEnd gives the index after the comment that starts at b[i], or -1 for a block comment with no end. A line
// comment ends before its newline.
func commentEnd(b []byte, i int) int {
	if b[i+1] == '/' {
		if j := bytes.IndexByte(b[i:], '\n'); j >= 0 {
			return i + j
		}
		return len(b)
	}
	if j := bytes.Index(b[i+2:], []byte("*/")); j >= 0 {
		return i + j + 4
	}
	return -1
}

// stringEnd gives the index after the JSON string that starts at the quote b[i].
func stringEnd(b []byte, i int) int {
	j := i + 1
	for ; j < len(b) && b[j] != '"'; j++ {
		if b[j] == '\\' {
			j++
		}
	}
	return min(j+1, len(b))
}
