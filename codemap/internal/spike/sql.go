package spike

import (
	"context"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Stmt is one SQL text with its dialect and a label for the report.
type Stmt struct {
	SQL, Dialect, Src string
}

// SQLProbe loads the library and calls parse and analyze for each statement.
type SQLProbe struct {
	// Rounds repeats the pass. The timing set has one sample for each round and statement.
	Rounds int
	// Version is the pinned version. An empty value skips the check.
	Version string
}

// SQLStats is the result of one run.
type SQLStats struct {
	Lib         string         `json:"lib"`
	Version     string         `json:"version"`
	LoadTime    string         `json:"load_time"`
	Stmts       int            `json:"stmts"`
	ParseOK     int            `json:"parse_ok"`
	AnalyzeOK   int            `json:"analyze_ok"`
	Queries     int            `json:"queries"`
	Parse       Dist           `json:"parse"`
	Analyze     Dist           `json:"analyze"`
	ParseFail   map[string]int `json:"parse_fail,omitempty"`
	AnalyzeFail map[string]int `json:"analyze_fail,omitempty"`
	FailSamples []string       `json:"fail_samples,omitempty"`
	AvgBytes    float64        `json:"avg_bytes"`
	Slowest     []string       `json:"slowest_analyze,omitempty"`
	ParseDecode Dist           `json:"parse_and_decode"`
	ASTBytes    float64        `json:"avg_ast_bytes"`
}

var queryStart = regexp.MustCompile(`(?is)^(\s|--[^\n]*(\n|$)|/\*.*?\*/)*(\(|select\b|with\b)`)

// Run measures stmts against the library at lib.
func (p *SQLProbe) Run(ctx context.Context, lib string, stmts []Stmt) (*SQLStats, error) {
	l, err := LoadLib(lib, p.Version)
	if err != nil {
		return nil, err
	}
	defer l.Close() //nolint:errcheck // spike
	return p.RunLoaded(ctx, l, lib, stmts)
}

// RunLoaded measures stmts against an open library.
func (p *SQLProbe) RunLoaded(ctx context.Context, l *Lib, lib string, stmts []Stmt) (*SQLStats, error) {
	rounds := max(p.Rounds, 1)
	st := &SQLStats{Lib: lib, Version: l.Version, LoadTime: l.LoadTime.String(), Stmts: len(stmts), ParseFail: map[string]int{}, AnalyzeFail: map[string]int{}}
	var pt, at, pdt []time.Duration
	var astBytes int
	var bytes int
	type slow struct {
		d   time.Duration
		src string
		n   int
	}
	var slows []slow
	for r := range rounds {
		for _, s := range stmts {
			if err := ctx.Err(); err != nil {
				return nil, err //nolint:wrapcheck // spike
			}
			t := time.Now()
			ast, perr := l.Parse(s.SQL, s.Dialect)
			pt = append(pt, time.Since(t))
			if perr == nil {
				var v any
				if err := json.Unmarshal(ast, &v); err == nil {
					pdt = append(pdt, time.Since(t))
				}
				if r == 0 {
					astBytes += len(ast)
				}
			}
			isQuery := queryStart.MatchString(s.SQL)
			var aerr error
			if isQuery {
				t = time.Now()
				_, aerr = l.AnalyzeRaw(s.SQL, s.Dialect)
				d := time.Since(t)
				at = append(at, d)
				if r == 0 {
					slows = append(slows, slow{d, s.Src, len(s.SQL)})
				}
			}
			if r > 0 {
				continue
			}
			bytes += len(s.SQL)
			if perr == nil {
				st.ParseOK++
			} else {
				st.note(st.ParseFail, s, perr)
			}
			if isQuery {
				st.Queries++
				if aerr == nil {
					st.AnalyzeOK++
				} else {
					st.note(st.AnalyzeFail, s, aerr)
				}
			}
		}
	}
	st.Parse, st.Analyze, st.ParseDecode = NewDist(pt), NewDist(at), NewDist(pdt)
	if st.ParseOK > 0 {
		st.ASTBytes = float64(astBytes) / float64(st.ParseOK)
	}
	sort.Slice(slows, func(i, j int) bool { return slows[i].d > slows[j].d })
	for i := 0; i < len(slows) && i < 5; i++ {
		st.Slowest = append(st.Slowest, fmt.Sprintf("%s %dB %s", slows[i].src, slows[i].n, slows[i].d))
	}
	if len(stmts) > 0 {
		st.AvgBytes = float64(bytes) / float64(len(stmts))
	}
	return st, nil
}

var digits = regexp.MustCompile(`\d+`)

func (st *SQLStats) note(m map[string]int, s Stmt, err error) {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	if i := strings.Index(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	key := digits.ReplaceAllString(msg, "N")
	if len(key) > 90 {
		key = key[:90]
	}
	m[key]++
	if len(st.FailSamples) < 12 {
		sql := strings.Join(strings.Fields(s.SQL), " ")
		if len(sql) > 160 {
			sql = sql[:160]
		}
		st.FailSamples = append(st.FailSamples, fmt.Sprintf("[%s] %s | %s", s.Src, msg, sql))
	}
}

// TopFailures gives the failure texts sorted by count.
func TopFailures(m map[string]int, n int) []string {
	type kv struct {
		k string
		v int
	}
	var kvs []kv
	for k, v := range m {
		kvs = append(kvs, kv{k, v})
	}
	sort.Slice(kvs, func(i, j int) bool { return kvs[i].v > kvs[j].v || (kvs[i].v == kvs[j].v && kvs[i].k < kvs[j].k) })
	var out []string
	for i := 0; i < len(kvs) && i < n; i++ {
		out = append(out, fmt.Sprintf("%d x %s", kvs[i].v, kvs[i].k))
	}
	return out
}

var sqlVerb = regexp.MustCompile(`(?is)^\s*(select|with|insert|update|delete|create|alter|drop|pragma|replace)\b`)

// GoSQLStrings lists the string literals of the Go files under root that start with a SQL verb.
func GoSQLStrings(root, dialect string) ([]Stmt, error) {
	var out []Stmt
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if n := d.Name(); n == ".git" || n == "vendor" || n == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") {
			return nil
		}
		f, err := parser.ParseFile(fset, p, nil, 0)
		if err != nil {
			return nil //nolint:nilerr // skip a file that does not parse
		}
		ast.Inspect(f, func(n ast.Node) bool {
			lit, ok := n.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil || len(s) < 12 || !sqlStmt(s) || !strings.ContainsAny(s, " \n\t") {
				return true
			}
			rel, _ := filepath.Rel(root, p)
			out = append(out, Stmt{SQL: s, Dialect: dialect, Src: fmt.Sprintf("%s:%d", rel, fset.Position(lit.Pos()).Line)})
			return true
		})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", root, err)
	}
	return out, nil
}

var sqlBody = regexp.MustCompile(`(?is)\b(from|into|set|table|index|values|view|trigger|pragma)\b`)

func sqlStmt(s string) bool { return sqlVerb.MatchString(s) && sqlBody.MatchString(s) }
