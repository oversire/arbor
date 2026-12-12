package codemap

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write the expected output of the fixtures") //nolint:gochecknoglobals // test flag

func TestSchemaFilesHaveVersion(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("schema/*.json")
	if err != nil || len(files) != 9 {
		t.Fatalf("schema files = %v, %v", files, err)
	}
	for _, f := range files {
		m := readSchema(t, filepath.Base(f))
		if m["x-codemap-schema"] != float64(SchemaVersion) {
			t.Errorf("%s: x-codemap-schema = %v", f, m["x-codemap-schema"])
		}
		if m["$schema"] != "https://json-schema.org/draft/2020-12/schema" {
			t.Errorf("%s: $schema = %v", f, m["$schema"])
		}
	}
}

func TestSchemaMatchesTypes(t *testing.T) {
	t.Parallel()
	tests := []struct {
		file, def string
		typ       reflect.Type
	}{
		{"index.json", "Index", reflect.TypeFor[Index]()},
		{"index.json", "IndexerInfo", reflect.TypeFor[IndexerInfo]()},
		{"index.json", "File", reflect.TypeFor[File]()},
		{"index.json", "Section", reflect.TypeFor[Section]()},
		{"index.json", "Symbol", reflect.TypeFor[Symbol]()},
		{"index.json", "Call", reflect.TypeFor[Call]()},
		{"index.json", "Fact", reflect.TypeFor[Fact]()},
		{"index.json", "IndexError", reflect.TypeFor[IndexError]()},
		{"index.json", "Entry", reflect.TypeFor[Entry]()},
		{"index.json", "Table", reflect.TypeFor[Table]()},
		{"index.json", "TableIndex", reflect.TypeFor[TableIndex]()},
		{"layout.json", "LayoutInput", reflect.TypeFor[LayoutInput]()},
		{"layout.json", "LayoutItem", reflect.TypeFor[LayoutItem]()},
		{"layout.json", "LayoutOutput", reflect.TypeFor[LayoutOutput]()},
		{"layout.json", "Rect", reflect.TypeFor[Rect]()},
		{"impact.json", "Impact", reflect.TypeFor[Impact]()},
		{"impact.json", "ImpactSummary", reflect.TypeFor[ImpactSummary]()},
		{"impact.json", "ImpactSymbol", reflect.TypeFor[ImpactSymbol]()},
		{"impact.json", "EntryPath", reflect.TypeFor[EntryPath]()},
		{"impact.json", "ImpactFile", reflect.TypeFor[ImpactFile]()},
		{"impact.json", "ImpactSection", reflect.TypeFor[ImpactSection]()},
		{"outline.json", "Outline", reflect.TypeFor[Outline]()},
		{"outline.json", "Focus", reflect.TypeFor[Focus]()},
		{"outline.json", "SymbolChange", reflect.TypeFor[SymbolChange]()},
		{"outline.json", "Row", reflect.TypeFor[Row]()},
		{"outline.json", "KindState", reflect.TypeFor[KindState]()},
		{"show.json", "Show", reflect.TypeFor[Show]()},
		{"marks.json", "Marks", reflect.TypeFor[Marks]()},
		{"marks.json", "MarkCount", reflect.TypeFor[MarkCount]()},
		{"marks.json", "Mark", reflect.TypeFor[Mark]()},
		{"marks.json", "MarkCell", reflect.TypeFor[MarkCell]()},
		{"marks.json", "Resource", reflect.TypeFor[Resource]()},
		{"marks.json", "FlowNode", reflect.TypeFor[FlowNode]()},
		{"marks.json", "FlowEdge", reflect.TypeFor[FlowEdge]()},
		{"marks.json", "SymbolMarks", reflect.TypeFor[SymbolMarks]()},
		{"scan.json", "ScanReport", reflect.TypeFor[ScanReport]()},
		{"scan.json", "ScanSide", reflect.TypeFor[ScanSide]()},
		{"scan.json", "ScanVersions", reflect.TypeFor[ScanVersions]()},
		{"scan.json", "ScanSummary", reflect.TypeFor[ScanSummary]()},
		{"scan.json", "Finding", reflect.TypeFor[Finding]()},
		{"scan.json", "LoopSite", reflect.TypeFor[LoopSite]()},
	}
	for _, tc := range tests {
		t.Run(tc.def, func(t *testing.T) {
			t.Parallel()
			defs := readSchema(t, tc.file)["$defs"].(map[string]any)
			def, ok := defs[tc.def].(map[string]any)
			if !ok {
				t.Fatalf("no $defs/%s in %s", tc.def, tc.file)
			}
			props := def["properties"].(map[string]any)
			var required []string
			for _, r := range def["required"].([]any) {
				required = append(required, r.(string))
			}
			var wantRequired, fields []string
			for f := range tc.typ.Fields() {
				if !f.IsExported() {
					continue
				}
				name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
				fields = append(fields, name)
				if _, ok := props[name]; !ok {
					t.Errorf("field %s (%s) is not in the schema", f.Name, name)
				}
				if !strings.Contains(opts, "omitempty") {
					wantRequired = append(wantRequired, name)
				}
			}
			if len(props) != len(fields) {
				t.Errorf("schema has %d properties, type has %d fields", len(props), len(fields))
			}
			slices.Sort(required)
			slices.Sort(wantRequired)
			if !slices.Equal(required, wantRequired) {
				t.Errorf("required = %v, want %v", required, wantRequired)
			}
		})
	}
}

func TestSchemaConstAndRefs(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"index.json", "layout.json", "show.json", "outline.json", "impact.json", "marks.json", "scan.json"} {
		m := readSchema(t, name)
		props := m["properties"]
		if root, ok := m["$ref"].(string); ok {
			props = m["$defs"].(map[string]any)[strings.TrimPrefix(root, "#/$defs/")].(map[string]any)["properties"]
		}
		c := props.(map[string]any)["schema"].(map[string]any)["const"]
		if c != float64(SchemaVersion) {
			t.Errorf("%s: schema const = %v", name, c)
		}
	}
}

func TestSymbolIDPattern(t *testing.T) {
	t.Parallel()
	defs := readSchema(t, "index.json")["$defs"].(map[string]any)
	re := regexp.MustCompile(defs["SymbolID"].(map[string]any)["pattern"].(string))
	good := []string{
		"events#Retention.Run", ".#main", "events#_test:TestRetentionKeepsNew", "store#Store",
		"store#Appender.Append", "events#init@retention.go", "events#init@retention.go.2", "a/b/c#_test:T.m",
		"app/a.py#Cart.total", "src/app.ts#default", "models/orders.sql#orders", "web/index.html#page",
	}
	bad := []string{"", "main", "events#", "#main", "events#Run now", "a#b#c", "a b#c"}
	for _, id := range good {
		if !re.MatchString(id) {
			t.Errorf("%q must match", id)
		}
	}
	for _, id := range bad {
		if re.MatchString(id) {
			t.Errorf("%q must not match", id)
		}
	}
}

func readSchema(t *testing.T, name string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("schema", name))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return m
}
