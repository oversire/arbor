package dbt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oversire/arbor/codemap"
	"github.com/oversire/arbor/codemap/internal/corpus"
	"github.com/oversire/arbor/codemap/internal/golden"
	"github.com/oversire/arbor/codemap/polyglot"
	"github.com/oversire/arbor/codemap/sqlfront"
)

var update = flag.Bool("update", false, "write the expected output of the golden cases") //nolint:gochecknoglobals // test flag

const fixedCommit = "9f2c41e0c3d8a7b6f5e4d3c2b1a0998877665544"

func TestDbtGolden(t *testing.T) {
	t.Parallel()
	golden.Run(t, filepath.Join("..", "testdata", "golden", "dbt"), *update, func(t *testing.T, src string) []byte {
		t.Helper()
		f := New(Options{})
		dt := dirTree(t, src)
		files, err := dt.Files(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if !f.Owns(files) {
			t.Error("Owns is false for a dbt project")
		}
		out := encode(t, full(t, newBuilder(f, nil, 0), dt))
		if *update && filepath.Base(filepath.Dir(src)) == "shop" {
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, out, "", "  "); err != nil {
				t.Fatal(err)
			}
			pretty.WriteByte('\n')
			if err := os.WriteFile(filepath.Join("..", "testdata", "fixtures", "index", "dbt.json"), pretty.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return out
	})
}

func TestDbtQueryFacts(t *testing.T) {
	t.Parallel()
	sql := sqlfront.New(sqlfront.Options{Lib: testLazy(t)})
	ix := full(t, newBuilder(New(Options{}), sql, 0), dirTree(t, shopSrc()))
	sym, ok := ix.Symbol("models/marts/customer_orders.sql#customer_orders")
	if !ok {
		t.Fatal("no customer_orders model")
	}
	if !slices.ContainsFunc(sym.Facts, func(f codemap.Fact) bool { return f.Kind == "join" && f.Line == 1 }) {
		t.Errorf("no join fact at line 1: %+v", sym.Facts)
	}
	if i := slices.IndexFunc(ix.Indexers, func(in codemap.IndexerInfo) bool { return in.Lang == "dbt" }); i < 0 || ix.Indexers[i].Analyzer == "" {
		t.Errorf("indexers = %+v", ix.Indexers)
	}
}

func TestDbtRenderStubs(t *testing.T) {
	t.Setenv("ARBOR_DBT_TEST_VAR", "from-the-environment")
	ms := &macroSet{Format: macroFormat, Bodies: map[string]string{}}
	env := renderEnv{adapter: "snowflake", model: "orders", project: "shop", vars: map[string]string{"v": "from-project"}}
	tests := []struct {
		name, src, want string
	}{
		{"ref", "{{ ref('a') }}|{{ ref('pkg', 'b') }}|{{ ref('c', v=2) }}", "a|b|c"},
		{"source", "{{ source('raw', 'orders') }}", "raw.orders"},
		{"config", "{{ config(materialized='table', tags=['x']) }}{{ config.get('materialized') }}|{{ config.get('nope', 'd') }}", "table|d"},
		{"var", "{{ var('v') }}|{{ var('w', 'dflt') }}|{{ var('z') }}", "from-project|dflt|var_z"},
		{"env_var", "{{ env_var('ARBOR_DBT_TEST_VAR', 'd') }}|{{ env_var('ARBOR_DBT_TEST_VAR') }}", "d|"},
		{"is_incremental", "{% if is_incremental() %}yes{% else %}no{% endif %}", "no"},
		{"this", "{{ this }}", "orders"},
		{"target", "{{ target.type }}", "snowflake"},
		{"return", "{% macro f() %}{{ return('r') }}{% endmacro %}{{ f() }}", "r"},
		{"dbt", "{{ dbt.current_timestamp() }}|{{ dbt.dateadd('day', 1, 'x') }}", "current_timestamp()|dateadd(day, 1, x)"},
	}
	for _, tc := range tests {
		r, err := ms.render(tc.src, env)
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if got := strings.TrimSpace(r.sql); got != tc.want {
			t.Errorf("%s: render = %q, want %q", tc.name, got, tc.want)
		}
		switch tc.name {
		case "ref":
			if !slices.Equal(r.refs, []string{"a", "b", "c"}) {
				t.Errorf("refs = %q", r.refs)
			}
		case "source":
			if !slices.Equal(r.sources, []string{"raw.orders"}) {
				t.Errorf("sources = %q", r.sources)
			}
		case "config":
			if !reflect.DeepEqual(r.config, map[string]string{"materialized": "table"}) {
				t.Errorf("config = %v", r.config)
			}
		}
	}
}

func TestDbtRewrites(t *testing.T) {
	t.Parallel()
	has := func(names ...string) func(string) bool {
		return func(n string) bool { return slices.Contains(names, n) }
	}
	tests := []struct {
		name, src, adapter string
		pkgs               []string
		has                func(string) bool
		want               string
	}{
		{"dispatch-default", "{{ adapter.dispatch('x', 'util')(a) }}", "snowflake", nil, has(), "{{ default__x(a) }}"},
		{"dispatch-adapter", "{{ adapter.dispatch('x', macro_namespace='util')(a) }}", "snowflake", nil, has("snowflake__x"), "{{ snowflake__x(a) }}"},
		{"pkg-namespace", "{{ util.safe(a) }} {{ other.f(b) }}", "", []string{"util"}, has(), "{{ util__safe(a) }} {{ other.f(b) }}"},
		{"config-get", "{{ config.get('k', 'd') }} {{ config.require('k') }}", "", nil, has(), "{{ config_get('k', 'd') }} {{ config_require('k') }}"},
		{"dbt-core-empty", "{{ dbt.current_timestamp() }}", "", nil, has(), "{{ dbtcore('current_timestamp') }}"},
		{"dbt-core-args", "{{ dbt.dateadd('day', 1, 'x') }}", "", nil, has(), "{{ dbtcore('dateadd', 'day', 1, 'x') }}"},
		{"trailing-comma", "{{ f(a, b,\n) }}", "", nil, has(), "{{ f(a, b\n) }}"},
	}
	for _, tc := range tests {
		if got := rewrite(tc.src, tc.pkgs, tc.adapter, tc.has); got != tc.want {
			t.Errorf("%s: rewrite = %q, want %q", tc.name, got, tc.want)
		}
	}
	blocks := func(text string) []string {
		var out []string
		for _, b := range macroBlocks(text) {
			out = append(out, b.name)
		}
		return out
	}
	mat := "{% materialization table, default %}{{ return({'relations': []}) }}{% endmaterialization %}\n{% macro m() %}x{% endmacro %}"
	if got := blocks(mat); !slices.Equal(got, []string{"m"}) {
		t.Errorf("materialization-skipped: macros = %q", got)
	}
	test := "{% test not_null(model, column_name) %}select 1{% endtest %}\n{% macro n() %}y{% endmacro %}"
	if got := blocks(test); !slices.Equal(got, []string{"n"}) {
		t.Errorf("test-block-skipped: macros = %q", got)
	}
	t.Run("bad-macro-left-out", func(t *testing.T) {
		t.Parallel()
		dt := treeOf(t, map[string]string{
			"dbt_project.yml": "name: p\nprofile: p\n",
			"macros/m.sql":    "{% macro good(x) %}{{ x }}{% endmacro %}\n{% macro bad(x) %}{{ x | }}{% endmacro %}\n",
			"models/a.sql":    "select 1",
		})
		f := New(Options{})
		ms, err := f.macros(context.Background(), dt, projectOf(t, f, dt))
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(ms.Bad, []string{"bad"}) || !ms.has("good") || ms.has("bad") {
			t.Errorf("bad = %q, bodies = %v", ms.Bad, ms.Bodies)
		}
	})
}

func TestDbtUnknownMacroStub(t *testing.T) {
	t.Parallel()
	q := &capture{}
	dt := treeOf(t, map[string]string{
		"dbt_project.yml": "name: p\nprofile: p\n",
		"models/a.sql":    "select 1 as id",
		"models/b.sql":    "select 2 as id",
		"models/c.sql":    "select 3 as id",
		"models/m.sql":    "select * from {{ ref('a') }} where {{ mystery_macro(ref('b')) }}\n{% if false %}{{ ref('c') }}{% endif %}\n",
	})
	ix := full(t, newBuilder(New(Options{}), q, 0), dt)
	if len(ix.Errors) != 0 {
		t.Errorf("errors = %+v", ix.Errors)
	}
	want := []string{"a ref ", "b ref ", "c ref name"}
	if got := callsOf(ix, "models/m.sql#m"); !slices.Equal(got, want) {
		t.Errorf("calls = %q, want %q", got, want)
	}
	if !slices.ContainsFunc(q.texts(), func(s string) bool { return strings.HasPrefix(s, "select * from a where") }) {
		t.Errorf("queries = %q", q.texts())
	}
}

func TestDbtNeedsDBFallsBack(t *testing.T) {
	t.Parallel()
	src := "{{ config(materialized='incremental') }}\n" +
		"{% set rows = run_query('select 1') %}\n" +
		"select * from {{ ref('a') }}\n" +
		"{% for c in ['x', 'y'] %}, {{ c }}{% endfor %}\n" +
		"{% if is_incremental() %}where t > 1{% endif %}\n"
	ms := &macroSet{Format: macroFormat, Bodies: map[string]string{}}
	if _, err := ms.render(src, renderEnv{model: "m"}); !errors.Is(err, ErrNeedsDB) {
		t.Errorf("render err = %v, want ErrNeedsDB", err)
	}
	if !needsDBStatic(src) || needsDBStatic("{{ adapter.dispatch('x')() }}") {
		t.Error("needsDBStatic is wrong")
	}
	q := &capture{}
	dt := treeOf(t, map[string]string{"dbt_project.yml": "name: p\n", "models/a.sql": "select 1", "models/m.sql": src})
	ix := full(t, newBuilder(New(Options{}), q, 0), dt)
	if len(ix.Errors) != 1 || ix.Errors[0].File != "models/m.sql" || !strings.HasPrefix(ix.Errors[0].Message, "render: needs a database") {
		t.Errorf("errors = %+v", ix.Errors)
	}
	if got := callsOf(ix, "models/m.sql#m"); !slices.Equal(got, []string{"a ref name"}) {
		t.Errorf("calls = %q", got)
	}
	if slices.ContainsFunc(q.queries(), func(qq codemap.Query) bool { return qq.Symbol == "models/m.sql#m" }) {
		t.Error("a model that needs a database has a query")
	}
	sym, _ := ix.Symbol("models/m.sql#m")
	if got := factKinds(sym); !slices.Equal(got, []string{"mat:incremental@1", "jinja:for c in ['x', 'y']@4", "incr:is_incremental()@5"}) {
		t.Errorf("facts = %q", got)
	}
}

func TestDbtAdapterType(t *testing.T) {
	t.Parallel()
	const secret = "hunter2-fake-password"
	same := "shop:\n  target: dev\n  outputs:\n    dev:\n      type: postgres\n      password: " + secret + "\n    prod:\n      type: postgres\n      password: " + secret + "\n"
	mixed := "shop:\n  target: prod\n  outputs:\n    dev:\n      type: duckdb\n      path: x.db\n    prod:\n      type: snowflake\n      password: " + secret + "\n"
	broken := "shop:\n  outputs: [\n    password: " + secret + "\n"
	noTarget := "shop:\n  outputs:\n    a:\n      type: duckdb\n    b:\n      type: snowflake\n      password: " + secret + "\n"
	tests := []struct {
		name, yaml, profile, want string
		err                       error
	}{
		{"same type", same, "shop", "postgres", nil},
		{"target type", mixed, "shop", "snowflake", nil},
		{"broken", broken, "shop", "", ErrProfiles},
		{"no target", noTarget, "shop", "", ErrProfiles},
		{"other profile", same, "other", "", ErrProfiles},
		{"no profile", same, "", "", ErrProfiles},
	}
	for _, tc := range tests {
		got, err := AdapterType([]byte(tc.yaml), tc.profile)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%s: AdapterType = %q, %v; want %q, %v", tc.name, got, err, tc.want, tc.err)
		}
		if err != nil && strings.Contains(err.Error(), secret) {
			t.Errorf("%s: the error holds the password", tc.name)
		}
	}
	var logs bytes.Buffer
	for _, body := range []string{broken, mixed} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "profiles.yml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		f := New(Options{EnvProfilesDir: dir})
		f.log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		dt := treeOf(t, map[string]string{"dbt_project.yml": "name: shop\nprofile: shop\n", "models/a.sql": "select 1"})
		full(t, newBuilder(f, nil, 0), dt)
	}
	if strings.Contains(logs.String(), secret) {
		t.Error("the log holds the password")
	}
}

func TestDbtDialectOrder(t *testing.T) {
	t.Parallel()
	profiles := func(typ string) string {
		return "shop:\n  target: dev\n  outputs:\n    dev:\n      type: " + typ + "\n"
	}
	manifest := `{"metadata": {"dbt_version": "1.10.0", "adapter_type": "snowflake"}, "nodes": {}}`
	tests := []struct {
		name                  string
		env, inTree, outside  string // profiles.yml in DBT_PROFILES_DIR, in the tree, in the project folder only
		home, manifest        string
		wantDialect, wantFrom string
	}{
		{"manifest", profiles("postgres"), "", "", profiles("duckdb"), manifest, "snowflake", "manifest"},
		{"env", profiles("postgres"), profiles("bigquery"), "", profiles("duckdb"), "", "postgresql", "profiles"},
		{"project in tree", "", profiles("bigquery"), "", profiles("duckdb"), "", "bigquery", "profiles"},
		{"project outside", "", "", profiles("redshift"), profiles("duckdb"), "", "redshift", "profiles"},
		{"home", "", "", "", profiles("duckdb"), "", "duckdb", "profiles"},
		{"spark", "", "", "", profiles("spark"), "", "databricks", "profiles"},
		{"unknown adapter", "", "", "", profiles("oracle"), "", "generic", "profiles"},
		{"none", "", "", "", "", "", "generic", "default"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			files := map[string]string{"dbt_project.yml": "name: shop\nprofile: shop\n", "models/a.sql": "select 1"}
			if tc.inTree != "" {
				files["profiles.yml"] = tc.inTree
			}
			dir := writeFiles(t, files)
			list := listFiles(t, dir)
			extra := map[string]string{}
			if tc.outside != "" {
				extra["profiles.yml"] = tc.outside
			}
			if tc.manifest != "" {
				extra["target/manifest.json"] = tc.manifest
			}
			for p, c := range extra {
				put(t, dir, p, c)
			}
			o := Options{}
			for _, d := range []struct {
				body string
				dst  *string
			}{{tc.env, &o.EnvProfilesDir}, {tc.home, &o.HomeProfilesDir}} {
				*d.dst = t.TempDir()
				if d.body != "" {
					put(t, *d.dst, "profiles.yml", d.body)
				}
			}
			q := &capture{}
			ix := full(t, newBuilder(New(o), q, 0), newDirTree(t, dir, list))
			i := slices.IndexFunc(ix.Indexers, func(in codemap.IndexerInfo) bool { return in.Lang == "dbt" })
			if i < 0 || ix.Indexers[i].Dialect != tc.wantDialect || ix.Indexers[i].DialectFrom != tc.wantFrom {
				t.Errorf("indexers = %+v, want %s from %s", ix.Indexers, tc.wantDialect, tc.wantFrom)
			}
			for _, qq := range q.queries() {
				if qq.Dialect != tc.wantDialect {
					t.Errorf("query dialect = %q", qq.Dialect)
				}
			}
		})
	}
}

func TestDbtNoManifest(t *testing.T) {
	t.Parallel()
	plain := full(t, newBuilder(New(Options{}), nil, 0), dirTree(t, shopSrc()))
	dir := t.TempDir()
	copyDir(t, shopSrc(), dir)
	put(t, dir, "target/manifest.json", `{"metadata": {"adapter_type": "postgres"}, "nodes": {}}`)
	withManifest := full(t, newBuilder(New(Options{}), nil, 0), dirTree(t, dir))
	if !reflect.DeepEqual(plain.Symbols, withManifest.Symbols) || !reflect.DeepEqual(plain.Calls, withManifest.Calls) {
		t.Error("a manifest changes the symbols or the calls")
	}
	if withManifest.Indexers[0].DialectFrom != "manifest" || plain.Indexers[0].DialectFrom != "default" {
		t.Errorf("indexers = %+v, %+v", plain.Indexers, withManifest.Indexers)
	}
}

func TestDbtPackagesOutside(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	copyDir(t, shopSrc(), dir)
	put(t, dir, ".gitignore", "dbt_packages/\ntarget/\n")
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "shop")
	commit := gitIn(t, dir, "rev-parse", "HEAD")
	trees := map[string]codemap.Tree{"dir": dirTree(t, dir), "commit": codemap.NewCommitTree(codemap.ExecGit{}, dir, commit)}
	var first []byte
	for name, tree := range trees {
		files, err := tree.Files(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(files, func(f codemap.TreeFile) bool { return strings.HasPrefix(f.Path, "dbt_packages/") }) {
			t.Fatalf("%s: the tree lists dbt_packages", name)
		}
		q := &capture{}
		ix := full(t, newBuilder(New(Options{}), q, 0), tree)
		text := ""
		for _, qq := range q.queries() {
			if qq.Symbol == "models/marts/orders_daily.sql#orders_daily" {
				text = qq.Text
			}
		}
		if !strings.Contains(text, "nullif(count(*), 0)") {
			t.Errorf("%s: the package macro did not render: %q", name, text)
		}
		ix.Files, ix.Sections = nil, nil
		b := encode(t, ix)
		if first == nil {
			first = b
		} else if !bytes.Equal(first, b) {
			t.Error("the commit tree and the folder tree give other symbols")
		}
	}
}

func TestDbtMacroCache(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	copyDir(t, shopSrc(), dir)
	cacheDir := t.TempDir()
	cache := codemap.NewDiskCache(cacheDir, 1<<30)
	ctx := context.Background()
	f1 := New(Options{Cache: cache})
	full(t, newBuilder(f1, nil, 0), dirTree(t, dir))
	p := projectOf(t, f1, dirTree(t, dir))
	if _, err := os.Stat(filepath.Join(cacheDir, "dbt", p.macroKey+".bin")); err != nil {
		t.Fatalf("no cache file: %v", err)
	}
	if f1.parses.Load() == 0 {
		t.Error("the first build parsed no macro")
	}
	f2 := New(Options{Cache: cache})
	ms, err := f2.macros(ctx, dirTree(t, dir), projectOf(t, f2, dirTree(t, dir)))
	if err != nil {
		t.Fatal(err)
	}
	if n := f2.parses.Load(); n != 0 || !ms.has("cents_to_dollars") || !ms.has("util__default__safe_divide") {
		t.Errorf("a disk hit parsed %d macros; bodies %d", n, len(ms.Bodies))
	}
	put(t, dir, "models/marts/new_model.sql", "select 1")
	if got := projectOf(t, New(Options{}), dirTree(t, dir)); got.macroKey != p.macroKey || got.key == p.key {
		t.Error("a new model changes the macro key, or does not change the project key")
	}
	put(t, dir, "macros/cents_to_dollars.sql", "{% macro cents_to_dollars(col) %}{{ col }} / 100{% endmacro %}\n")
	if got := projectOf(t, New(Options{}), dirTree(t, dir)); got.macroKey == p.macroKey {
		t.Error("a macro edit does not change the macro key")
	}
}

func TestDbtUnits(t *testing.T) {
	t.Parallel()
	files := map[string]string{
		"other/x.sql":                        "select 1",
		"wh/dbt_project.yml":                 "name: wh\n",
		"wh/models/a.sql":                    "select 1",
		"wh/models/b.sql":                    "select * from {{ ref('a') }}",
		"wh/models/schema.yml":               "version: 2\n",
		"wh/macros/m.sql":                    "{% macro m() %}1{% endmacro %}",
		"wh/seeds/s.csv":                     "a\n1\n",
		"wh/analyses/q.sql":                  "select 1",
		"wh/README.md":                       "x",
		"wh/dbt_packages/p/dbt_project.yml":  "name: p\n",
		"wh/dbt_packages/p/models/z.sql":     "select 1",
		"wh/target/compiled/wh/models/a.sql": "select 1",
	}
	f := New(Options{})
	units := unitsOf(t, f, files)
	var got []string
	for _, u := range units {
		got = append(got, u.ID+"="+strings.Join(u.Files, ","))
	}
	want := []string{
		"wh/dbt_project.yml=wh/analyses/q.sql,wh/dbt_project.yml", "wh/macros/m.sql=wh/macros/m.sql",
		"wh/models/a.sql=wh/models/a.sql", "wh/models/b.sql=wh/models/b.sql", "wh/models/schema.yml=wh/models/schema.yml",
		"wh/seeds/s.csv=wh/seeds/s.csv",
	}
	if !slices.Equal(got, want) {
		t.Errorf("units = %q, want %q", got, want)
	}
	for _, set := range []map[string]string{files, {"other/x.sql": "select 1", "dbt_packages/p/dbt_project.yml": "name: p\n"}, {"target/dbt_project.yml": "name: t\n"}} {
		list := listFiles(t, writeFiles(t, set))
		if owns, n := f.Owns(list), len(unitsOf(t, New(Options{}), set)); owns != (n > 0) {
			t.Errorf("Owns = %v, units = %d", owns, n)
		}
	}
	keys := func(changed map[string]string) map[string]string {
		next := map[string]string{}
		for k, v := range files {
			next[k] = v
		}
		for k, v := range changed {
			next[k] = v
		}
		out := map[string]string{}
		for _, u := range unitsOf(t, New(Options{}), next) {
			out[u.ID] = u.Key
		}
		return out
	}
	base := keys(nil)
	model := keys(map[string]string{"wh/models/a.sql": "select 2"})
	for id, k := range base {
		if (model[id] != k) != (id == "wh/models/a.sql") {
			t.Errorf("a model edit: key of %s changed = %v", id, model[id] != k)
		}
	}
	macro := keys(map[string]string{"wh/macros/m.sql": "{% macro m() %}2{% endmacro %}"})
	for id, k := range base {
		if macro[id] == k {
			t.Errorf("a macro edit does not change the key of %s", id)
		}
	}
}

func TestDbtOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	copyDir(t, shopSrc(), dir)
	put(t, dir, "models/marts/payments_report.sql", "select * from {{ ref('stg_payments') }}")
	ctx := context.Background()
	f := New(Options{})
	b := newBuilder(f, nil, 0)
	ix := full(t, b, dirTree(t, dir))
	steps := []struct {
		name    string
		changes map[string]string // "" deletes the file
		renders int64             // -1 does not check
	}{
		{"edit a model", map[string]string{"models/staging/stg_orders.sql": "select id, status, amount, created_at from {{ source('raw', 'orders') }}"}, 1},
		{"add a model that another model refs", map[string]string{"models/staging/stg_payments.sql": "select 1 as id"}, -1},
		{"delete a model", map[string]string{"models/staging/stg_customers.sql": ""}, -1},
		{"edit a macro", map[string]string{"macros/cents_to_dollars.sql": "{% macro cents_to_dollars(col) %}{{ col }} / 100{% endmacro %}\n"}, -1},
	}
	for _, st := range steps {
		var changes []codemap.Change
		for p, c := range st.changes {
			status := "M"
			if _, err := os.Stat(filepath.Join(dir, p)); errors.Is(err, fs.ErrNotExist) {
				status = "A"
			}
			if c == "" {
				status = "D"
				if err := os.Remove(filepath.Join(dir, p)); err != nil {
					t.Fatal(err)
				}
			} else {
				put(t, dir, p, c)
			}
			changes = append(changes, codemap.Change{Path: p, Status: status})
		}
		before := f.renders.Load()
		next, err := b.Overlay(ctx, ix, dirTree(t, dir), changes)
		if err != nil {
			t.Fatalf("%s: %v", st.name, err)
		}
		if n := f.renders.Load() - before; st.renders >= 0 && n != st.renders {
			t.Errorf("%s: rendered %d models, want %d", st.name, n, st.renders)
		}
		want := full(t, newBuilder(New(Options{}), nil, 0), dirTree(t, dir))
		if got, w := encode(t, next), encode(t, want); !bytes.Equal(got, w) {
			t.Errorf("%s: Overlay differs from Full:\n%s\n%s", st.name, got, w)
		}
		ix = next
	}
	if got := callsOf(ix, "models/marts/payments_report.sql#payments_report"); !slices.Equal(got, []string{"stg_payments ref "}) {
		t.Errorf("payments_report calls = %q", got)
	}
}

func TestDbtDeterministic(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	paths, err := corpus.Write(dir, corpus.Spec{Lang: "dbt", Files: 60, FuncsPerFile: 3, CallsPerFunc: 2, Macros: 20, Seed: 4})
	if err != nil {
		t.Fatal(err)
	}
	var outs [][]byte
	for _, workers := range []int{1, 8} {
		ix := full(t, newBuilder(New(Options{}), nil, workers), corpusTree(t, dir, paths))
		if len(ix.Errors) != 0 {
			t.Errorf("errors = %+v", ix.Errors[:min(3, len(ix.Errors))])
		}
		outs = append(outs, encode(t, ix))
	}
	if !bytes.Equal(outs[0], outs[1]) {
		t.Error("1 and 8 workers give other bytes")
	}
}

// TestDbtCheckLocal checks a dbt project on this machine (scripts/dbt-check.sh DIR). It prints counts only:
// no name and no path.
func TestDbtCheckLocal(t *testing.T) {
	dir := os.Getenv("ARBOR_DBT_CHECK")
	if dir == "" {
		t.Skip("set ARBOR_DBT_CHECK to a dbt project folder")
	}
	ctx := context.Background()
	f := New(Options{Cache: codemap.NewDiskCache(t.TempDir(), 1<<30)})
	dt := dirTree(t, dir)
	files, err := dt.Files(ctx)
	if err != nil {
		t.Fatal(err)
	}
	projects, byRoot, err := f.layout(ctx, dt, files, true)
	if err != nil || len(projects) == 0 {
		t.Fatalf("no dbt project: %v", err)
	}
	p := projects[0]
	start := time.Now()
	ms, err := f.macros(ctx, dt, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("macros: %d parsed, %d left out, load %s", len(ms.Bodies), len(ms.Bad), time.Since(start).Round(time.Millisecond))
	manifest := manifestEdges(filepath.Join(dir, filepath.FromSlash(p.root), p.targetDir, "manifest.json"))
	lib := polyglot.NewLazy(t.TempDir())
	defer lib.Close()
	l, libErr := lib.Lib(ctx)
	var models, rendered, static, atRender, parsed, checked, equal int
	for _, tf := range byRoot[p.root] {
		if p.kindOf(tf.Path) != unitModel {
			continue
		}
		models++
		b, err := dt.Read(ctx, tf.Path)
		if err != nil {
			t.Fatal(err)
		}
		name := stem(tf.Path)
		if needsDBStatic(string(b)) {
			static++
		}
		r, err := ms.render(string(b), renderEnv{adapter: p.adapter, model: name, project: p.name, vars: p.vars})
		if errors.Is(err, ErrNeedsDB) {
			atRender++
		}
		if err != nil {
			continue
		}
		rendered++
		if libErr == nil {
			if _, err := l.Parse(ctx, r.sql, p.dialect); err == nil {
				parsed++
			}
		}
		if want, ok := manifest[name]; ok {
			checked++
			if slices.Equal(uniq(r.refs), uniq(want[0])) && slices.Equal(uniq(r.sources), uniq(want[1])) {
				equal++
			}
		}
	}
	share := func(a, b int) string {
		return fmt.Sprintf("%d of %d (%.1f %%)", a, b, 100*float64(a)/float64(max(b, 1)))
	}
	t.Logf("models: %d; rendered: %s; needs a database: %d static, %d at render", models, share(rendered, models), static, atRender)
	if libErr == nil {
		t.Logf("polyglot parse (%s): %s", p.dialect, share(parsed, rendered))
	} else {
		t.Logf("polyglot: no library")
	}
	if manifest == nil {
		t.Logf("edges: no target/manifest.json")
	} else {
		t.Logf("edges equal to the manifest: %s", share(equal, checked))
	}
	cacheDir := t.TempDir()
	for _, round := range []string{"cold", "warm"} {
		var q codemap.QueryAnalyzer
		if libErr == nil {
			q = sqlfront.New(sqlfront.Options{Lib: lib, Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		}
		start := time.Now()
		ix := full(t, newBuilder(New(Options{Cache: codemap.NewDiskCache(cacheDir, 1<<30)}), q, 0), dt)
		t.Logf("full build %s: %s, %d symbols, %d calls, %d errors", round, time.Since(start).Round(time.Millisecond), len(ix.Symbols), len(ix.Calls), len(ix.Errors))
	}
}

func BenchmarkDbtFull(b *testing.B) {
	lib, suffix := benchLazy(b)
	dir := b.TempDir()
	paths, err := corpus.Write(dir, corpus.Spec{Lang: "dbt", Files: 600, FuncsPerFile: 3, CallsPerFunc: 2, Macros: 1500, Seed: 1})
	if err != nil {
		b.Fatal(err)
	}
	trees := []struct {
		name string
		tree codemap.Tree
	}{{"gen-600", corpusTree(b, dir, paths)}}
	for _, r := range corpus.Repos(filepath.Join("..", "testdata", "bench-repos.txt"), os.Getenv) {
		trees = append(trees, struct {
			name string
			tree codemap.Tree
		}{"real/" + r.Name, dirTree(b, r.Dir)})
	}
	build := func(b *testing.B, tree codemap.Tree, cacheDir string) {
		b.Helper()
		var q codemap.QueryAnalyzer
		if lib != nil {
			q = sqlfront.New(sqlfront.Options{Lib: lib, Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		}
		f := New(Options{Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		if _, err := newBuilder(f, q, 0).Full(context.Background(), tree, fixedCommit, "root"); err != nil {
			b.Fatal(err)
		}
	}
	for _, tr := range trees {
		b.Run(tr.name+"/cold"+suffix, func(b *testing.B) {
			root := b.TempDir()
			b.ResetTimer()
			for i := range b.N {
				build(b, tr.tree, filepath.Join(root, fmt.Sprint(i)))
			}
		})
		b.Run(tr.name+"/warm-macros"+suffix, func(b *testing.B) {
			cache := b.TempDir()
			build(b, tr.tree, cache)
			b.ResetTimer()
			for range b.N {
				build(b, tr.tree, cache)
			}
		})
	}
}

func BenchmarkDbtBranch(b *testing.B) {
	lib, suffix := benchLazy(b)
	b.Run("gen-600-changed-20"+suffix, func(b *testing.B) {
		spec := corpus.Spec{Lang: "dbt", Files: 600, FuncsPerFile: 3, CallsPerFunc: 2, Macros: 1500, Seed: 1}
		baseDir, headDir := b.TempDir(), b.TempDir()
		paths, err := corpus.Write(baseDir, spec)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := corpus.Write(headDir, spec); err != nil {
			b.Fatal(err)
		}
		var changed []string
		for _, p := range paths {
			if strings.HasPrefix(p, "models/m") && len(changed) < 20 {
				changed = append(changed, p)
			}
		}
		if err := corpus.Mutate(headDir, changed, 9); err != nil {
			b.Fatal(err)
		}
		changes := make([]codemap.Change, len(changed))
		for i, p := range changed {
			changes[i] = codemap.Change{Path: p, Status: "M"}
		}
		cacheDir := b.TempDir()
		var q codemap.QueryAnalyzer
		if lib != nil {
			q = sqlfront.New(sqlfront.Options{Lib: lib, Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		}
		f := New(Options{Cache: codemap.NewDiskCache(cacheDir, 1<<30)})
		ctx := context.Background()
		baseTree, headTree := corpusTree(b, baseDir, paths), corpusTree(b, headDir, paths)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			// A new builder in each round, so that the Part LRU holds only the base, as after a commit scan.
			b.StopTimer()
			bl := newBuilder(f, q, 0)
			base, err := bl.Full(ctx, baseTree, fixedCommit, "root")
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			if _, err := bl.Overlay(ctx, base, headTree, changes); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// capture is a QueryAnalyzer that keeps the queries.
type capture struct {
	mu   sync.Mutex
	list []codemap.Query
}

func (c *capture) Analyzer() string { return "capture" }

func (c *capture) Analyze(_ context.Context, q codemap.Query) ([]codemap.Fact, []codemap.Table, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list = append(c.list, q)
	return nil, nil, nil
}

func (c *capture) queries() []codemap.Query {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.list)
}

func (c *capture) texts() []string {
	var out []string
	for _, q := range c.queries() {
		out = append(out, q.Text)
	}
	return out
}

func newBuilder(f *Frontend, q codemap.QueryAnalyzer, workers int) *codemap.Builder {
	now := func() time.Time { return time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC) }
	return codemap.NewBuilder(codemap.BuilderOptions{Now: now, Frontends: []codemap.Frontend{f}, Queries: q, Workers: workers})
}

func full(tb testing.TB, b *codemap.Builder, tree codemap.Tree) *codemap.Index {
	tb.Helper()
	ix, err := b.Full(context.Background(), tree, fixedCommit, "golden")
	if err != nil {
		tb.Fatal(err)
	}
	return ix
}

func encode(tb testing.TB, ix *codemap.Index) []byte {
	tb.Helper()
	var out bytes.Buffer
	if err := ix.Encode(&out); err != nil {
		tb.Fatal(err)
	}
	return out.Bytes()
}

// projectOf gives the first project of a tree, read fresh.
func projectOf(tb testing.TB, f *Frontend, tree codemap.Tree) *project {
	tb.Helper()
	files, err := tree.Files(context.Background())
	if err != nil {
		tb.Fatal(err)
	}
	projects, _, err := f.layout(context.Background(), tree, files, true)
	if err != nil || len(projects) == 0 {
		tb.Fatalf("no project: %v", err)
	}
	return projects[0]
}

func unitsOf(t *testing.T, f *Frontend, files map[string]string) []codemap.Unit {
	t.Helper()
	dir := writeFiles(t, files)
	list := listFiles(t, dir)
	units, err := f.Units(context.Background(), newDirTree(t, dir, list), list)
	if err != nil {
		t.Fatal(err)
	}
	return units
}

// callsOf gives "<target name> <via> <conf>" for each call of a symbol.
func callsOf(ix *codemap.Index, id string) []string {
	var out []string
	for _, c := range ix.Callees(id) {
		_, name, _ := strings.Cut(c.To, "#")
		out = append(out, name+" "+c.Via+" "+c.Conf)
	}
	slices.Sort(out)
	return out
}

func factKinds(s codemap.Symbol) []string {
	var out []string
	for _, f := range s.Facts {
		out = append(out, fmt.Sprintf("%s:%s@%d", f.Kind, f.Value, f.Line))
	}
	return out
}

// manifestEdges reads depends_on of each model of a manifest: [refs, sources] by model name. A missing file gives nil.
func manifestEdges(file string) map[string][2][]string {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var m struct {
		Nodes map[string]struct {
			ResourceType string `json:"resource_type"`
			Name         string `json:"name"`
			DependsOn    struct {
				Nodes []string `json:"nodes"`
			} `json:"depends_on"`
		} `json:"nodes"`
	}
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	out := map[string][2][]string{}
	for _, n := range m.Nodes {
		if n.ResourceType != "model" {
			continue
		}
		var e [2][]string
		for _, d := range n.DependsOn.Nodes {
			parts := strings.Split(d, ".")
			switch parts[0] {
			case "model", "seed", "snapshot":
				e[0] = append(e[0], parts[len(parts)-1])
			case "source":
				if len(parts) >= 4 {
					e[1] = append(e[1], parts[len(parts)-2]+"."+parts[len(parts)-1])
				}
			}
		}
		out[n.Name] = e
	}
	return out
}

// testLazy loads the library into a new folder. With no library it skips, or fails when ARBOR_REQUIRE_POLYGLOT=1.
func testLazy(t *testing.T) *polyglot.Lazy {
	t.Helper()
	z := polyglot.NewLazy(t.TempDir())
	if _, err := z.Lib(context.Background()); err != nil {
		skipNoLib(t, err)
	}
	t.Cleanup(func() { _ = z.Close() }) // the test is done; a close error changes nothing
	return z
}

// benchLazy loads the library before the timer. With no library it gives nil and the name suffix /nolib.
func benchLazy(b *testing.B) (*polyglot.Lazy, string) {
	b.Helper()
	z := polyglot.NewLazy(b.TempDir())
	if _, err := z.Lib(context.Background()); err != nil {
		if errors.Is(err, polyglot.ErrNotEmbedded) || errors.Is(err, polyglot.ErrUnsupported) {
			return nil, "/nolib"
		}
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = z.Close() }) // the benchmark is done; a close error changes nothing
	return z, ""
}

func skipNoLib(tb testing.TB, err error) {
	tb.Helper()
	if errors.Is(err, polyglot.ErrNotEmbedded) || errors.Is(err, polyglot.ErrUnsupported) {
		if os.Getenv("ARBOR_REQUIRE_POLYGLOT") == "1" {
			tb.Fatalf("ARBOR_REQUIRE_POLYGLOT=1: %v", err)
		}
		tb.Skipf("no polyglot library: %v (run scripts/polyglot.sh build)", err)
	}
	tb.Fatal(err)
}

// dirTree gives a DirTree of the files under dir. dbt_packages/, target/, .git/ and the other folders of listFiles
// stay out, as files that git ignores.
func dirTree(tb testing.TB, dir string) *codemap.DirTree {
	tb.Helper()
	return newDirTree(tb, dir, listFiles(tb, dir))
}

func newDirTree(tb testing.TB, dir string, list []codemap.TreeFile) *codemap.DirTree {
	tb.Helper()
	dt, err := codemap.NewDirTree(dir, list)
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { dt.Close() })
	return dt
}

// listFiles lists the files under dir with their blob hashes, sorted. dbt_packages/, target/, .git/, logs/, .venv/
// and node_modules/ stay out.
func listFiles(tb testing.TB, dir string) []codemap.TreeFile {
	tb.Helper()
	var list []codemap.TreeFile
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == "dbt_packages" || n == "target" || n == ".git" || n == "logs" || n == ".venv" || n == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		content, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		list = append(list, codemap.TreeFile{Path: filepath.ToSlash(rel), Hash: codemap.BlobHash(content), Size: int64(len(content))})
		return err
	})
	if err != nil {
		tb.Fatal(err)
	}
	slices.SortFunc(list, func(x, y codemap.TreeFile) int { return strings.Compare(x.Path, y.Path) })
	return list
}

// corpusTree gives a DirTree of the corpus paths plus dbt_project.yml.
func corpusTree(tb testing.TB, dir string, paths []string) *codemap.DirTree {
	tb.Helper()
	var list []codemap.TreeFile
	for _, p := range append(slices.Clone(paths), "dbt_project.yml") {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(p)))
		if err != nil {
			tb.Fatal(err)
		}
		list = append(list, codemap.TreeFile{Path: p, Hash: codemap.BlobHash(b), Size: int64(len(b))})
	}
	slices.SortFunc(list, func(x, y codemap.TreeFile) int { return strings.Compare(x.Path, y.Path) })
	return newDirTree(tb, dir, list)
}

// treeOf writes the files into a new folder and gives its DirTree.
func treeOf(t *testing.T, files map[string]string) *codemap.DirTree {
	t.Helper()
	return dirTree(t, writeFiles(t, files))
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for p, c := range files {
		put(t, dir, p, c)
	}
	return dir
}

func put(tb testing.TB, dir, rel, content string) {
	tb.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		tb.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		tb.Fatal(err)
	}
}

// copyDir copies all files of src (with dbt_packages/) to dst.
func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		put(t, dst, filepath.ToSlash(rel), string(b))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// gitIn runs git in dir with a fixed identity and gives the trimmed output.
func gitIn(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "-c", "core.hooksPath=/dev/null", "-C", dir}, args...)
	out, err := exec.Command("git", full...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func shopSrc() string { return filepath.Join("..", "testdata", "golden", "dbt", "shop", "src") }
