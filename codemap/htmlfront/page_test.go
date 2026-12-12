package htmlfront

import (
	"bytes"
	"slices"
	"strings"
	"testing"
)

func TestBlankTemplates(t *testing.T) {
	t.Parallel()
	in := []byte("var a = {{a}};\n{% if x\n %}\nvar b = '<% y %>'\n")
	out := blankTemplates(in)
	if len(out) != len(in) {
		t.Fatalf("len %d, want %d", len(out), len(in))
	}
	for i := range in {
		if (in[i] == '\n') != (out[i] == '\n') {
			t.Errorf("newline moved at %d: %q", i, out)
		}
	}
	sp := func(n int) string { return strings.Repeat(" ", n) }
	if want := "var a = " + sp(5) + ";\n" + sp(7) + "\n" + sp(3) + "\nvar b = '" + sp(7) + "'\n"; string(out) != want {
		t.Errorf("out = %q, want %q", out, want)
	}
	if got := blankTemplates([]byte("{{a}}")); string(got) != "     " {
		t.Errorf("{{a}} gives %q", got)
	}
	plain := []byte("var a = 1\n")
	if got := blankTemplates(plain); &got[0] != &plain[0] {
		t.Error("text with no tag must give the same slice")
	}
}

func TestClassify(t *testing.T) {
	t.Parallel()
	tests := []struct {
		in          string
		host, local string
		ok          bool
	}{
		{"https://CDN.x:8443/a.js?v=1", "cdn.x:8443", "", true},
		{"//cdn.x/a.js", "cdn.x", "", true},
		{"HTTP://X.COM", "x.com", "", true},
		{"  http://y.test/a  ", "y.test", "", true},
		{"a.js?v=1#h", "", "a.js", true},
		{"/a.js", "", "/a.js", true},
		{"../lib/b.js", "", "../lib/b.js", true},
		{"data:image/png;base64,AAAA", "", "", false},
		{"blob:https://x.test/1", "", "", false},
		{"javascript:void(0)", "", "", false},
		{"mailto:a@x.test", "", "", false},
		{"tel:+100", "", "", false},
		{"about:blank", "", "", false},
		{"#top", "", "", false},
		{"", "", "", false},
		{"ftp://x", "", "", false},
		{"{{ u }}", "", "", false},
		{"/static/{% url %}", "", "", false},
		{"https://", "", "", false},
	}
	for _, tc := range tests {
		host, local, ok := classify(tc.in)
		if host != tc.host || local != tc.local || ok != tc.ok {
			t.Errorf("classify(%q) = %q, %q, %v; want %q, %q, %v", tc.in, host, local, ok, tc.host, tc.local, tc.ok)
		}
	}
}

func TestSrcTargets(t *testing.T) {
	t.Parallel()
	tests := []struct {
		page, local string
		want        []string
	}{
		{"web/public/index.html", "/src/main.tsx", []string{"web/public/src/main.tsx", "web/src/main.tsx", "src/main.tsx"}},
		{"web/public/index.html", "./a.js", []string{"web/public/a.js"}},
		{"web/public/index.html", "../a.js", []string{"web/a.js"}},
		{"web/public/index.html", "../../../x.js", nil},
		{"index.html", "/a.js", []string{"a.js"}},
		{"index.html", "/../a.js", nil},
	}
	for _, tc := range tests {
		if got := srcTargets(tc.page, tc.local); !slices.Equal(got, tc.want) {
			t.Errorf("srcTargets(%s, %s) = %q, want %q", tc.page, tc.local, got, tc.want)
		}
	}
}

func TestScanPageLines(t *testing.T) {
	t.Parallel()
	src := []byte("<html>\n<head>\n<title>T &amp; U</title>\n<meta name=Description content=\"First one. Second one.\">\n</head>\n" +
		"<body>\n<script src=\"/a.js\"></script>\n<script>\nvar x = 1\n</script>\n<script type=\"application/json\">{}</script>\n</body>\n")
	r := scanPage("p.html", src)
	if r.title != "T & U" || r.desc != "First one." || r.lines != 12 {
		t.Errorf("title %q, desc %q, lines %d", r.title, r.desc, r.lines)
	}
	if len(r.srcs) != 1 || r.srcs[0] != (ref{line: 7, target: "/a.js"}) {
		t.Errorf("srcs = %+v", r.srcs)
	}
	if len(r.scripts) != 1 || r.scripts[0].line != 8 || !bytes.Equal(r.scripts[0].src, []byte("\nvar x = 1\n")) {
		t.Errorf("scripts = %+v", r.scripts)
	}
}
