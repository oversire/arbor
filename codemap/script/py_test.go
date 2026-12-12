package script

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/oversire/arbor/codemap"
)

func TestPyUnits(t *testing.T) {
	t.Parallel()
	s := newPy(t)
	files := []codemap.TreeFile{
		{Path: "a.py", Hash: "1"}, {Path: "pkg/__init__.py", Hash: "2"}, {Path: ".venv/x.py", Hash: "3"},
		{Path: "env/lib/site-packages/x.py", Hash: "4"}, {Path: "pkg/__pycache__/a.py", Hash: "5"},
		{Path: "vendor/v.py", Hash: "6"}, {Path: "node_modules/x.py", Hash: "7"}, {Path: "a.js", Hash: "8"},
		{Path: "tests/test_a.py", Hash: "9"}, {Path: "pyproject.toml", Hash: "10"},
	}
	units, err := s.Units(context.Background(), nil, files)
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]codemap.TreeFile{}
	for _, f := range files {
		byPath[f.Path] = f
	}
	var ids []string
	for _, u := range units {
		ids = append(ids, u.ID)
		if u.Key != codemap.UnitKey(byPath[u.ID]) {
			t.Errorf("%s key = %s, want the key of the file alone", u.ID, u.Key)
		}
	}
	if want := []string{"a.py", "pkg/__init__.py", "tests/test_a.py"}; !slices.Equal(ids, want) {
		t.Errorf("units = %q, want %q", ids, want)
	}
	for _, p := range []string{"pyproject.toml", "tsconfig.json", "setup.cfg"} {
		if s.Global(p) {
			t.Errorf("Global(%s) = true", p)
		}
	}
	jsUnits, err := newJS(t).Units(context.Background(), nil, files)
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(jsUnits, func(u codemap.Unit) bool { return strings.HasSuffix(u.ID, ".py") }) {
		t.Error("the js front end claims a .py file")
	}
}

func TestPyImports(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{
		"pkg/__init__.py":     "def init_fn():\n    pass\n",
		"pkg/a.py":            "def f():\n    pass\n\n\nclass K:\n    def __init__(self):\n        pass\n\n    def m(self):\n        pass\n",
		"pkg/sub/__init__.py": "",
		"pkg/sub/b.py": "from ..a import f\nfrom .. import a\nfrom . import c\nimport pkg.a as m\nimport pkg.a\n" +
			"from pkg import init_fn\nfrom pkg.a import K\nfrom lib import helper\nfrom .missing import gone\nimport os\n\n\n" +
			"def g():\n    f()\n    a.f()\n    c.h()\n    m.f()\n    pkg.a.f()\n    init_fn()\n    K()\n    K.m()\n    helper()\n    gone()\n    os.getcwd()\n",
		"pkg/sub/c.py":        "def h():\n    pass\n",
		"src/lib/__init__.py": "def helper():\n    pass\n",
	}))
	want := []string{
		"pkg/__init__.py#init_fn", "pkg/a.py#K.__init__", "pkg/a.py#K.m", "pkg/a.py#f", "pkg/sub/c.py#h", "src/lib/__init__.py#helper",
	}
	if got := calleeIDs(ix, "pkg/sub/b.py#g"); !slices.Equal(got, want) {
		t.Errorf("g calls = %q, want %q", got, want)
	}
	for _, c := range ix.Callees("pkg/sub/b.py#g") {
		if c.To == "pkg/a.py#f" && c.Count != 4 {
			t.Errorf("f count = %d, want 4", c.Count)
		}
	}
}

func TestPySelfCalls(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"a.py": `class Base:
    def base_m(self):
        pass


class C(Base):
    def save(self):
        pass

    def run(this):
        this.save()
        this.base_m()

    @classmethod
    def make(cls):
        pass

    @classmethod
    def build(cls):
        return cls.make()

    @staticmethod
    def st(self):
        self.save()
`}))
	tests := map[string][]string{"a.py#C.run": {"a.py#C.save"}, "a.py#C.build": {"a.py#C.make"}, "a.py#C.st": nil}
	for id, want := range tests {
		if got := calleeIDs(ix, id); !slices.Equal(got, want) {
			t.Errorf("%s calls = %q, want %q", id, got, want)
		}
		for _, c := range ix.Callees(id) {
			if c.Via != "self" {
				t.Errorf("%s via = %q", id, c.Via)
			}
		}
	}
	s, ok := ix.Symbol("a.py#C.save")
	if !ok || s.Kind != "method" || s.Recv != "C" || !s.Exported {
		t.Errorf("C.save = %+v, %v", s, ok)
	}
}

func TestPyLoops(t *testing.T) {
	t.Parallel()
	loops := map[string]string{
		"for_loop":   "for x in o:\n        h()\n        requests.get('/x')",
		"while_loop": "while o:\n        h()\n        requests.get('/x')",
		"list_comp":  "return [(h(), requests.get('/x')) for x in o]",
		"set_comp":   "return {(h(), requests.get('/x')) for x in o}",
		"dict_comp":  "return {h(): requests.get('/x') for x in o}",
		"gen_expr":   "return list((h(), requests.get('/x')) for x in o)",
	}
	var src strings.Builder
	src.WriteString("import requests\n\n\ndef h():\n    pass\n")
	for name, body := range loops {
		src.WriteString("\n\ndef " + name + "(o):\n    " + body + "\n")
	}
	src.WriteString("\n\ndef iterable_once():\n    return [x for x in requests.get('/x')]\n")
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"l.py": src.String()}))
	for name := range loops {
		s, _ := ix.Symbol("l.py#" + name)
		var got []string
		for _, f := range s.Facts {
			got = append(got, f.Kind+" "+f.Value+" "+boolText(f.InLoop))
		}
		slices.Sort(got)
		if want := []string{"loop l.py#h false", "out requests.get true"}; !slices.Equal(got, want) {
			t.Errorf("%s facts = %q, want %q", name, got, want)
		}
	}
	if s, _ := ix.Symbol("l.py#iterable_once"); len(s.Facts) != 1 || s.Facts[0].InLoop {
		t.Errorf("the iterable of a comprehension is in a loop: %+v", s.Facts)
	}
}

func TestPyOpenMode(t *testing.T) {
	t.Parallel()
	ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"a.py": `def read(p):
    open(p)


def write(p):
    open(p, "w")


def append(p):
    with open(p, mode="a") as fh:
        fh.write("x")


def update(p):
    open(p, "r+")


def named():
    return open("conf.ini", "rb")


def shadow(open):
    open("x")
`}))
	want := map[string]string{"read": "R", "write": "W", "append": "W", "update": "W", "named": "R conf.ini"}
	for name, w := range want {
		s, _ := ix.Symbol("a.py#" + name)
		if len(s.Facts) != 1 || s.Facts[0].Kind != "disk" || s.Facts[0].Value != "open" {
			t.Errorf("%s facts = %+v", name, s.Facts)
			continue
		}
		if got := strings.TrimSpace(s.Facts[0].Op + " " + s.Facts[0].Detail); got != w {
			t.Errorf("%s = %q, want %q", name, got, w)
		}
	}
	if s, _ := ix.Symbol("a.py#shadow"); len(s.Facts) != 0 {
		t.Errorf("a parameter open gives %+v", s.Facts)
	}
}

func TestPySQLText(t *testing.T) {
	t.Parallel()
	src := `import psycopg2

conn = psycopg2.connect("")
TABLE_SQL = "SELECT id FROM accounts"


def by_fstring(cur, uid):
    cur.execute(f"SELECT name FROM users WHERE id = {uid}")


def by_percent(cur, uid):
    cur.execute("SELECT name FROM users WHERE id = %s AND kind = '%(k)s'" % (uid, "x"))


def by_format(cur, uid):
    cur.execute("SELECT name FROM users WHERE id = {}".format(uid))


def by_plus(cur, where):
    cur.executemany("SELECT name FROM users " + where, [])


def by_const(cur):
    cur.execute(TABLE_SQL)


def not_sql(cache, key):
    cache.execute(key)
`
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"db.py": src})
	tree := dirTree(t, dir)
	files, err := tree.Files(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	part, err := newPy(t).Index(context.Background(), tree, files, []string{"db.py"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, q := range part.Queries {
		if q.Dialect != "postgres" {
			t.Errorf("%s dialect = %q", q.Symbol, q.Dialect)
		}
		got[strings.TrimPrefix(q.Symbol, "db.py#")] = q.Text
	}
	want := map[string]string{
		"by_fstring": "SELECT name FROM users WHERE id = ?",
		"by_percent": "SELECT name FROM users WHERE id = ? AND kind = '?'",
		"by_format":  "SELECT name FROM users WHERE id = ?",
		"by_plus":    "SELECT name FROM users ?",
		"by_const":   "SELECT id FROM accounts",
	}
	for name, w := range want {
		if got[name] != w {
			t.Errorf("%s query = %q, want %q", name, got[name], w)
		}
	}
	if _, ok := got["not_sql"]; ok || len(got) != len(want) {
		t.Errorf("queries = %q", got)
	}
	for _, s := range part.Symbols {
		if s.Name == "by_fstring" && (len(s.Facts) != 1 || s.Facts[0].Value != "SELECT users" || s.Facts[0].Conf != "name") {
			t.Errorf("by_fstring facts = %+v", s.Facts)
		}
	}
}

func testPyNoTimeoutFlag(t *testing.T) {
	t.Parallel()
	tests := []struct {
		call string
		flag bool
	}{
		{"requests.get(u)", true},
		{"requests.get(u, timeout=3)", false},
		{"requests.post(u, json=body)", true},
		{"requests.get(u, **opts)", false},
		{"requests.Session().get(u)", true},
		{"httpx.get(u)", false},
		{"urlopen(u)", true},
		{"urlopen(u, timeout=1)", false},
	}
	for _, tc := range tests {
		src := "import httpx\nimport requests\nfrom urllib.request import urlopen\n\n\ndef f(u, body, opts):\n    " + tc.call + "\n"
		ix := full(t, newBuilder(t, 0), treeOf(t, map[string]string{"a.py": src}))
		s, _ := ix.Symbol("a.py#f")
		if len(s.Facts) != 1 || s.Facts[0].Kind != "out" || slices.Contains(s.Facts[0].Flags, "no-timeout") != tc.flag {
			t.Errorf("%s: facts = %+v, want flag %v", tc.call, s.Facts, tc.flag)
		}
	}
}

func testPyOverlayEqualsFull(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{
		"src/pkg/__init__.py": "",
		"src/pkg/a.py":        "from .b import b\nfrom .c import c\nfrom .gone import gone\n\n\ndef a():\n    b()\n    c()\n    gone()\n",
		"src/pkg/b.py":        "import requests\n\n\ndef b():\n    requests.get('/b')\n",
		"src/pkg/d.py":        "from .a import a\n\n\ndef d():\n    a()\n",
		"src/pkg/e.py":        "from .b import b\n\n\ndef e():\n    b()\n",
		"src/pkg/gone.py":     "def gone():\n    pass\n",
		"src/app.py":          "from pkg.c import c\n\n\ndef run():\n    c()\n",
	})
	ctx := context.Background()
	bl := newBuilder(t, 0)
	base := full(t, bl, dirTree(t, dir))
	writeFiles(t, dir, map[string]string{
		"src/pkg/b.py": "import requests\n\n\ndef b():\n    for x in [1]:\n        requests.get('/b')\n",
		"src/pkg/d.py": "from .a import a\n\n\ndef d():\n    a()\n    a()\n",
		"src/pkg/e.py": "def e():\n    pass\n",
		"src/pkg/c.py": "import requests\n\n\ndef c():\n    requests.get('/c')\n",
	})
	if err := os.Remove(filepath.Join(dir, "src", "pkg", "gone.py")); err != nil {
		t.Fatal(err)
	}
	changes := []codemap.Change{
		{Path: "src/pkg/b.py", Status: "M"}, {Path: "src/pkg/c.py", Status: "A"}, {Path: "src/pkg/d.py", Status: "M"},
		{Path: "src/pkg/e.py", Status: "M"}, {Path: "src/pkg/gone.py", Status: "D"},
	}
	head := dirTree(t, dir)
	over, err := bl.Overlay(ctx, base, head, changes)
	if err != nil {
		t.Fatal(err)
	}
	want := full(t, newBuilder(t, 0), head)
	if a, b := encode(t, over), encode(t, want); !bytes.Equal(a, b) {
		t.Errorf("overlay differs from full:\n%s\n%s", a, b)
	}
	if got := calleeIDs(want, "src/pkg/a.py#a"); !slices.Equal(got, []string{"src/pkg/b.py#b", "src/pkg/c.py#c"}) {
		t.Errorf("a calls = %q, want b and the added c", got)
	}
	if got := calleeIDs(want, "src/app.py#run"); !slices.Equal(got, []string{"src/pkg/c.py#c"}) {
		t.Errorf("run calls = %q, want the added c through src/", got)
	}
}

// newPy gives the py front end with the embedded catalog.
func newPy(tb testing.TB) *Script {
	tb.Helper()
	cat, err := EmbeddedCatalog("py")
	if err != nil {
		tb.Fatal(err)
	}
	s, err := NewPython(cat)
	if err != nil {
		tb.Fatal(err)
	}
	return s
}

// calleeIDs gives the sorted targets of the calls of a symbol.
func calleeIDs(ix *codemap.Index, id string) []string {
	var out []string
	for _, c := range ix.Callees(id) {
		out = append(out, c.To)
	}
	slices.Sort(out)
	return out
}
