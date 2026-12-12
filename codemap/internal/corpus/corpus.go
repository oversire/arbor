// Package corpus writes fixed source trees for the benchmarks. The same Spec gives the same bytes.
package corpus

import (
	"bufio"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// ErrLang means that the language is not in the list: go, js, ts, tsx, py, sql, dbt, html.
var ErrLang = errors.New("corpus: unknown language")

// Spec describes one corpus. For sql and dbt, a function is a statement or a CTE, and a call is a join or a ref.
// Macros is the count of dbt macros: half in macros/ and half in the package dbt_packages/util/.
type Spec struct {
	Lang                              string
	Files, FuncsPerFile, CallsPerFunc int
	Macros                            int
	Seed                              int64
}

// Repo is one real repo of the benchmarks.
type Repo struct{ Name, Dir string }

const groupSize = 10 // files in one folder

type gen struct {
	s   Spec
	rng *rand.Rand
}

// Repos lists the repos of listFile that are in the folder ARBOR_BENCH_REPOS, and the paths of ARBOR_BENCH_LOCAL
// (separated by ":"). A line of listFile is "name url commit". Without both variables it gives none.
func Repos(listFile string, getenv func(string) string) []Repo {
	var out []Repo
	if root := getenv("ARBOR_BENCH_REPOS"); root != "" {
		if f, err := os.Open(listFile); err == nil {
			defer f.Close()
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				fields := strings.Fields(sc.Text())
				if len(fields) < 3 || strings.HasPrefix(fields[0], "#") {
					continue
				}
				if dir := filepath.Join(root, fields[0]); isDir(dir) {
					out = append(out, Repo{fields[0], dir})
				}
			}
		}
	}
	for p := range strings.SplitSeq(getenv("ARBOR_BENCH_LOCAL"), ":") {
		if p != "" && isDir(p) {
			out = append(out, Repo{filepath.Base(p), p})
		}
	}
	return out
}

// Write writes the corpus under dir and gives the sorted slash paths of the source files, relative to dir.
// A Go corpus also gets a go.mod, and a dbt corpus gets a dbt_project.yml. These two are not in the list.
// A dbt corpus also gets models/sources.yml and the macros, which are in the list. The package macros in
// dbt_packages/ are not in the list: git ignores them.
func Write(dir string, s Spec) ([]string, error) {
	g := &gen{s: s, rng: rand.New(rand.NewPCG(uint64(s.Seed), 0x9e3779b97f4a7c15))}
	file, extra, err := g.generator()
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, s.Files)
	for f := range s.Files {
		p, body := file(f)
		if err := put(dir, p, body); err != nil {
			return nil, err
		}
		out = append(out, p)
		if s.Lang == "py" && f%groupSize == 0 {
			if err := put(dir, path.Join(path.Dir(p), "__init__.py"), ""); err != nil {
				return nil, err
			}
		}
	}
	for p, body := range extra {
		if err := put(dir, p, body); err != nil {
			return nil, err
		}
	}
	if s.Lang == "dbt" {
		more, err := g.dbtExtra(dir)
		if err != nil {
			return nil, err
		}
		out = append(out, more...)
	}
	slices.Sort(out)
	return out, nil
}

// generator gives the file maker of the language and the extra files that are not in the list.
func (g *gen) generator() (func(f int) (string, string), map[string]string, error) {
	switch g.s.Lang {
	case "go":
		return g.goFile, map[string]string{"go.mod": "module corpus\n\ngo 1.22\n"}, nil
	case "js", "ts", "tsx":
		return g.scriptFile, nil, nil
	case "py":
		return g.pyFile, nil, nil
	case "html":
		return g.htmlFile, nil, nil
	case "sql":
		return g.sqlFile, nil, nil
	case "dbt":
		return g.dbtFile, map[string]string{"dbt_project.yml": "name: corpus\nversion: '1.0'\nprofile: corpus\nmodel-paths: [models]\n"}, nil
	}
	return nil, nil, fmt.Errorf("%w: %q", ErrLang, g.s.Lang)
}

// dbtExtra writes models/sources.yml, the project macros and the package macros. It gives the paths that are
// not in dbt_packages/.
func (g *gen) dbtExtra(dir string) ([]string, error) {
	var src strings.Builder
	src.WriteString("version: 2\n\nsources:\n  - name: raw\n    tables:\n")
	for i := range 7 {
		fmt.Fprintf(&src, "      - name: events_%d\n", i)
	}
	out := []string{"models/sources.yml"}
	files := map[string]string{
		"models/sources.yml":                src.String(),
		"dbt_packages/util/dbt_project.yml": "name: util\nversion: '1.0'\nmacro-paths: [macros]\n",
	}
	for i := range g.s.Macros / 2 {
		p := fmt.Sprintf("macros/cm_%04d.sql", i)
		files[p] = fmt.Sprintf("{%% macro cm_%04d(col) %%}lower({{ col }}){%% endmacro %%}\n", i)
		out = append(out, p)
		files[fmt.Sprintf("dbt_packages/util/macros/pm_%04d.sql", i)] = fmt.Sprintf(
			"{%% macro pm_%04[1]d(col) %%}{{ return(adapter.dispatch('pm_%04[1]d', 'util')(col)) }}{%% endmacro %%}\n\n"+
				"{%% macro default__pm_%04[1]d(col) %%}coalesce({{ col }}, 0){%% endmacro %%}\n", i)
	}
	for _, p := range slices.Sorted(maps.Keys(files)) {
		if err := put(dir, p, files[p]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Mutate changes the given files for a branch-like scan. It adds a function with a call in a loop and an I/O call.
// A SQL file gets a cross join. A dbt model gets a ref in a Jinja loop.
func Mutate(dir string, paths []string, seed int64) error {
	for _, p := range paths {
		full := filepath.Join(dir, filepath.FromSlash(p))
		b, err := os.ReadFile(full)
		if err != nil {
			return fmt.Errorf("mutate corpus: %w", err)
		}
		add, err := mutation(p, string(b), seed)
		if err != nil {
			return err
		}
		if err := os.WriteFile(full, append(b, add...), 0o644); err != nil {
			return fmt.Errorf("mutate corpus: %w", err)
		}
	}
	return nil
}

func mutation(p, body string, seed int64) (string, error) {
	id := strings.TrimSuffix(path.Base(p), path.Ext(p))
	num := id[strings.LastIndexAny(id, "_f")+1:]
	switch path.Ext(p) {
	case ".go":
		return fmt.Sprintf("\nfunc Mutated%d() {\n\tfor k := 0; k < 3; k++ {\n\t\tF%s_0()\n\t\t_, _ = os.ReadFile(\"mutated.txt\")\n\t}\n}\n", seed, num), nil
	case ".js", ".ts", ".tsx":
		return fmt.Sprintf("\nexport async function mutated%d() {\n  for (let k = 0; k < 3; k++) {\n    f%s_0(k)\n    await fetch('http://mutated.example/' + k)\n  }\n}\n", seed, num), nil
	case ".py":
		return fmt.Sprintf("\n\ndef mutated%d():\n    for k in range(3):\n        f%s_0(k)\n        requests.get('http://mutated.example/%%d' %% k)\n", seed, num), nil
	case ".html":
		return fmt.Sprintf("\n<script>\nasync function mutated%d() {\n  for (let k = 0; k < 3; k++) {\n    await fetch('http://mutated.example/' + k)\n  }\n}\n</script>\n", seed), nil
	case ".sql":
		if strings.Contains(body, "{{") {
			return fmt.Sprintf("\n{%% for i in range(3) %%}\n-- mutated%d {{ ref('model_0000') }}\n{%% endfor %%}\n", seed), nil
		}
		return fmt.Sprintf("\nSELECT * FROM mutated%d_a CROSS JOIN mutated%d_b ORDER BY 1;\n", seed, seed), nil
	}
	return "", fmt.Errorf("%w: %s", ErrLang, p)
}

// pick gives a call target that comes before (f, i): same folder, earlier file or earlier function. ok is false for the first function.
func (g *gen) pick(f, i int) (tf, tj int, ok bool) {
	lo := f / groupSize * groupSize
	n := (f-lo)*g.s.FuncsPerFile + i
	if n == 0 {
		return 0, 0, false
	}
	k := g.rng.IntN(n)
	return lo + k/g.s.FuncsPerFile, k % g.s.FuncsPerFile, true
}

func dirOf(f int) string { return fmt.Sprintf("pkg%03d", f/groupSize) }

func (g *gen) goFile(f int) (string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "package %s\n\nimport \"os\"\n\nvar _ = os.Args\n", dirOf(f))
	for i := range g.s.FuncsPerFile {
		fmt.Fprintf(&b, "\nfunc F%04d_%d() {\n", f, i)
		for range g.s.CallsPerFunc {
			if tf, tj, ok := g.pick(f, i); ok {
				fmt.Fprintf(&b, "\tF%04d_%d()\n", tf, tj)
			}
		}
		if i%4 == 0 {
			b.WriteString("\tfor k := 0; k < 3; k++ {\n\t\t_, _ = os.ReadFile(\"data.txt\")\n\t}\n")
		}
		b.WriteString("}\n")
	}
	return fmt.Sprintf("%s/f%04d.go", dirOf(f), f), b.String()
}

// imports collects the targets of one file: file number -> function numbers.
type imports map[int]map[int]bool

func (m imports) add(f, j int) {
	if m[f] == nil {
		m[f] = map[int]bool{}
	}
	m[f][j] = true
}

// lines renders one import line for each target file. format has the verbs: names, file number.
func (m imports) lines(format, prefix string) string {
	var out strings.Builder
	for _, tf := range slices.Sorted(maps.Keys(m)) {
		names := make([]string, 0, len(m[tf]))
		for _, j := range slices.Sorted(maps.Keys(m[tf])) {
			names = append(names, fmt.Sprintf("%s%04d_%d", prefix, tf, j))
		}
		fmt.Fprintf(&out, format, strings.Join(names, ", "), tf)
	}
	return out.String()
}

func (g *gen) scriptFile(f int) (string, string) {
	ts := g.s.Lang != "js"
	imp := imports{}
	var body strings.Builder
	for i := range g.s.FuncsPerFile {
		sig := "(n)"
		if ts {
			sig = "(n: number): Promise<number>"
		}
		fmt.Fprintf(&body, "\nexport async function f%04d_%d%s {\n", f, i, sig)
		for range g.s.CallsPerFunc {
			if tf, tj, ok := g.pick(f, i); ok {
				if tf != f {
					imp.add(tf, tj)
				}
				fmt.Fprintf(&body, "  await f%04d_%d(n)\n", tf, tj)
			}
		}
		if i%4 == 0 {
			body.WriteString("  for (let k = 0; k < 3; k++) {\n    await fetch('http://example.test/' + k)\n  }\n")
		}
		if i%7 == 0 {
			body.WriteString("  await db.query('SELECT id, name FROM users u JOIN orders o ON o.user_id = u.id WHERE u.id = ' + n)\n")
		}
		body.WriteString("  return n\n}\n")
	}
	if g.s.Lang == "tsx" {
		fmt.Fprintf(&body, "\nexport function C%04d(props: { n: number }) {\n  return <div>{props.n}</div>\n}\n", f)
	}
	head, format := "const db = { query: async (q) => q }\n", "import { %s } from './f%04[2]d.js'\n"
	if ts {
		head, format = "declare const db: { query(q: string): Promise<unknown> }\n", "import { %s } from './f%04[2]d'\n"
	}
	return fmt.Sprintf("%s/f%04d.%s", dirOf(f), f, g.s.Lang), head + imp.lines(format, "f") + body.String()
}

func (g *gen) pyFile(f int) (string, string) {
	imp := imports{}
	var body strings.Builder
	for i := range g.s.FuncsPerFile {
		fmt.Fprintf(&body, "\n\ndef f%04d_%d(n):\n", f, i)
		for range g.s.CallsPerFunc {
			if tf, tj, ok := g.pick(f, i); ok {
				if tf != f {
					imp.add(tf, tj)
				}
				fmt.Fprintf(&body, "    f%04d_%d(n)\n", tf, tj)
			}
		}
		if i%4 == 0 {
			body.WriteString("    for k in range(3):\n        requests.get('http://example.test/%d' % k)\n")
		}
		if i%7 == 0 {
			body.WriteString("    cur.execute('SELECT id, name FROM users u JOIN orders o ON o.user_id = u.id WHERE u.id = %s', (n,))\n")
		}
		body.WriteString("    return n\n")
	}
	return fmt.Sprintf("%s/f%04d.py", dirOf(f), f), "import requests\n\ncur = None\n" + imp.lines("from .f%04[2]d import %[1]s\n", "f") + body.String()
}

// htmlFile makes one page: a title, a description, external assets, a local module script that does not exist,
// paragraphs, a form and one inline script. A call of the inline script goes to an earlier function of the page,
// because a call across pages is not possible for inline code.
func (g *gen) htmlFile(f int) (string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "<!doctype html>\n<html>\n<head>\n  <meta charset=\"utf-8\">\n  <title>Page %04d</title>\n", f)
	fmt.Fprintf(&b, "  <meta name=\"description\" content=\"Page %04d of the corpus. It has text and one script.\">\n", f)
	b.WriteString("  <link rel=\"stylesheet\" href=\"https://cdn.example.test/site.css?v=1\">\n")
	b.WriteString("  <script src=\"https://cdn.example.test/lib.js\"></script>\n")
	fmt.Fprintf(&b, "  <script type=\"module\" src=\"./f%04d.js\"></script>\n</head>\n<body>\n", f)
	for i := range g.s.FuncsPerFile * 5 {
		fmt.Fprintf(&b, "  <p>Paragraph %d of page %04d.</p>\n", i, f)
	}
	fmt.Fprintf(&b, "  <img src=\"https://img.example.test/p%04d.png\" alt=\"\">\n", f)
	b.WriteString("  <form action=\"https://api.example.test/submit\" method=\"post\"><input name=\"q\"></form>\n  <script>\n")
	for i := range g.s.FuncsPerFile {
		fmt.Fprintf(&b, "    async function h%04d_%d(n) {\n", f, i)
		for range g.s.CallsPerFunc {
			if i > 0 {
				fmt.Fprintf(&b, "      await h%04d_%d(n)\n", f, g.rng.IntN(i))
			}
		}
		if i%4 == 0 {
			b.WriteString("      for (let k = 0; k < 3; k++) {\n        await fetch('/api/' + k)\n      }\n")
		}
		b.WriteString("      return n\n    }\n")
	}
	b.WriteString("  </script>\n</body>\n</html>\n")
	return fmt.Sprintf("%s/f%04d.html", dirOf(f), f), b.String()
}

// sqlFile makes one migration-like file: a table, an index and one query for each function.
func (g *gen) sqlFile(f int) (string, string) {
	var b strings.Builder
	fmt.Fprintf(&b, "CREATE TABLE t%04d (id integer PRIMARY KEY, owner_id integer, created_at timestamp, name text);\n", f)
	fmt.Fprintf(&b, "CREATE INDEX t%04d_owner ON t%04d (owner_id);\n", f, f)
	for i := range g.s.FuncsPerFile {
		fmt.Fprintf(&b, "\nSELECT a.id, lower(a.name) AS n, count(*) AS c FROM t%04d a", f)
		for j := range g.s.CallsPerFunc {
			t := g.rng.IntN(f + 1)
			if (f+i+j)%11 == 0 {
				fmt.Fprintf(&b, " CROSS JOIN t%04d j%d", t, j)
			} else {
				fmt.Fprintf(&b, " JOIN t%04d j%d ON j%d.owner_id = a.id", t, j, j)
			}
		}
		b.WriteString(" WHERE a.created_at > '2020-01-01' AND lower(a.name) = 'x' GROUP BY a.id, a.name")
		if i%3 == 0 {
			b.WriteString(" ORDER BY c DESC")
		}
		b.WriteString(";\n")
	}
	return fmt.Sprintf("sql/f%04d.sql", f), b.String()
}

// dbtFile makes one model. A function is a CTE and a call is a ref. With macros, some models call one project
// macro or one package macro (a fixed rule by file number).
func (g *gen) dbtFile(f int) (string, string) {
	var b strings.Builder
	mat := "view"
	if f%3 == 0 {
		mat = "table"
	}
	fmt.Fprintf(&b, "{{ config(materialized='%s') }}\n\nwith\n", mat)
	for i := range g.s.FuncsPerFile {
		fmt.Fprintf(&b, "c%d as (\n  select a.id, a.name, sum(a.amount) as total\n  from {{ source('raw', 'events_%d') }} a\n", i, f%7)
		for j := range g.s.CallsPerFunc {
			if f > 0 {
				fmt.Fprintf(&b, "  left join {{ ref('model_%04d') }} r%d on r%d.id = a.id\n", g.rng.IntN(f), j, j)
			}
		}
		b.WriteString("  where a.created_at > '2020-01-01'\n")
		if half := g.s.Macros / 2; i == 0 && half > 0 {
			switch f % 4 {
			case 1:
				fmt.Fprintf(&b, "  and {{ cm_%04d('a.name') }} is not null\n", f%half)
			case 2:
				fmt.Fprintf(&b, "  and {{ util.pm_%04d('a.amount') }} > 0\n", f%half)
			}
		}
		if i == 0 {
			b.WriteString("  {% if is_incremental() %}\n  and a.created_at > (select max(created_at) from {{ this }})\n  {% endif %}\n")
		}
		b.WriteString("  group by 1, 2\n),\n")
	}
	b.WriteString("final as (\n")
	for i := range g.s.FuncsPerFile {
		if i > 0 {
			b.WriteString("  union all\n")
		}
		fmt.Fprintf(&b, "  select id, name, total from c%d\n", i)
	}
	b.WriteString(")\nselect * from final\n")
	return fmt.Sprintf("models/m%03d/model_%04d.sql", f/groupSize, f), b.String()
}

func put(dir, rel, body string) error {
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("write corpus: %w", err)
	}
	if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
		return fmt.Errorf("write corpus: %w", err)
	}
	return nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
