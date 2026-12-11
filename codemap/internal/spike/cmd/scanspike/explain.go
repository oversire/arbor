package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/oversire/arbor/codemap/internal/spike"
)

var examples = []struct{ name, dialect, sql string }{
	{"inner-join", "postgresql", "SELECT o.id, c.name FROM orders o JOIN customers c ON c.id = o.customer_id WHERE o.total > 10"},
	{"left-join", "postgresql", "SELECT o.id FROM orders o LEFT JOIN customers c ON c.id = o.customer_id"},
	{"cross-join", "postgresql", "SELECT a.x, b.y FROM a CROSS JOIN b"},
	{"comma-join", "postgresql", "SELECT a.x FROM a, b WHERE a.id = b.id"},
	{"comma-join-no-pred", "postgresql", "SELECT a.x FROM a, b"},
	{"join-no-on", "postgresql", "SELECT a.x FROM a JOIN b ON 1 = 1"},
	{"fn-on-filter", "postgresql", "SELECT id FROM users WHERE lower(email) = 'x' AND created_at > now() - interval '1 day'"},
	{"cast-on-filter", "postgresql", "SELECT id FROM users WHERE CAST(id AS text) = '5' AND name LIKE '%x'"},
	{"plain-filter", "postgresql", "SELECT id FROM users WHERE email = 'x'"},
	{"no-filter-scan", "postgresql", "SELECT id, name FROM big_table"},
	{"star", "postgresql", "SELECT * FROM users"},
	{"qualified-star", "postgresql", "SELECT u.*, o.id FROM users u JOIN orders o ON o.uid = u.id"},
	{"distinct-order", "postgresql", "SELECT DISTINCT name FROM users ORDER BY name"},
	{"group-having", "postgresql", "SELECT dept, count(*) FROM emp GROUP BY dept HAVING count(*) > 2"},
	{"union", "postgresql", "SELECT a FROM t UNION SELECT a FROM u"},
	{"union-all", "postgresql", "SELECT a FROM t UNION ALL SELECT a FROM u"},
	{"window", "postgresql", "SELECT a, row_number() OVER (PARTITION BY b ORDER BY c) AS rn FROM t"},
	{"cte-subquery", "snowflake", "WITH x AS (SELECT id FROM t WHERE id > 1) SELECT x.id FROM x WHERE x.id IN (SELECT id FROM u)"},
	{"create-table", "postgresql", "CREATE TABLE t (id int PRIMARY KEY, name text)"},
	{"create-index", "postgresql", "CREATE UNIQUE INDEX idx_t_name ON t (name)"},
	{"insert", "sqlite", "INSERT INTO t (a, b) VALUES (?, ?)"},
	{"qualify-snowflake", "snowflake", "SELECT id FROM t QUALIFY row_number() OVER (PARTITION BY id ORDER BY ts DESC) = 1"},
}

func cmdExplain(args []string) error {
	fs := flag.NewFlagSet("explain", flag.ExitOnError)
	lib := fs.String("lib", os.Getenv("ARBOR_POLYGLOT_LIB"), "polyglot library")
	raw := fs.Bool("raw", false, "print the raw JSON")
	_ = fs.Parse(args)
	l, err := spike.LoadLib(*lib, polyglotVersion)
	if err != nil {
		return err
	}
	for _, e := range examples {
		fmt.Printf("## %s [%s]\n%s\n", e.name, e.dialect, e.sql)
		a, err := l.AnalyzeRaw(e.sql, e.dialect)
		if err != nil {
			fmt.Println("analyze error:", err)
		} else if *raw {
			fmt.Println(string(a))
		} else {
			fmt.Println(summary(a))
		}
		p, err := l.Parse(e.sql, e.dialect)
		if err != nil {
			fmt.Println("parse error:", err)
			continue
		}
		fmt.Println("ast:", joinKinds(p))
		if *raw {
			fmt.Println(string(p))
		}
	}
	return nil
}

// summary keeps the keys that the facts need.
func summary(raw []byte) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return err.Error()
	}
	keep := map[string]any{"shape": m["shape"]}
	rels := []string{}
	for _, r := range m["relations"].([]any) {
		rm := r.(map[string]any)
		rels = append(rels, fmt.Sprintf("%v(%v)", rm["name"], rm["kind"]))
	}
	keep["relations"] = rels
	var uses []string
	for _, u := range m["columnUses"].([]any) {
		um := u.(map[string]any)
		var cols []string
		for _, r := range um["references"].([]any) {
			rm := r.(map[string]any)
			cols = append(cols, fmt.Sprintf("%v.%v", rm["table"], rm["column"]))
		}
		uses = append(uses, fmt.Sprintf("%v{%v}%v", um["context"], um["expressionSql"], cols))
	}
	keep["uses"] = uses
	keep["stars"] = m["starProjections"]
	keep["setops"] = m["setOperations"]
	var projs []string
	for _, p := range m["projections"].([]any) {
		pm := p.(map[string]any)
		projs = append(projs, fmt.Sprintf("%v/%v", pm["transformKind"], pm["transformFunction"]))
	}
	keep["projections"] = projs
	b, _ := json.Marshal(keep)
	return string(b)
}

// joinKinds walks the AST JSON and lists each join: its kind and whether it has an ON or USING part.
func joinKinds(raw []byte) string {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err.Error()
	}
	var out []string
	var walk func(any)
	walk = func(n any) {
		switch x := n.(type) {
		case map[string]any:
			if joins, ok := x["joins"].([]any); ok {
				for _, j := range joins {
					jm, _ := j.(map[string]any)
					out = append(out, fmt.Sprintf("kind=%v on=%v using=%v", jm["kind"], jm["on"] != nil, jm["using"]))
				}
			}
			for _, c := range x {
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	walk(v)
	if len(out) == 0 {
		return "no joins"
	}
	b, _ := json.Marshal(out)
	return string(b)
}
