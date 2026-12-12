package codemap

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestFixturesRoundTrip(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob(filepath.Join("testdata", "fixtures", "index", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no index fixtures: %v", err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(b))
			dec.DisallowUnknownFields()
			var strict Index
			if err := dec.Decode(&strict); err != nil {
				t.Fatalf("strict decode: %v", err)
			}
			if err := strict.Validate(); err != nil {
				t.Fatalf("validate: %v", err)
			}
			ix, err := Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := ix.Encode(&out); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(asAny(t, b), asAny(t, out.Bytes())) {
				t.Errorf("encoded JSON differs from the fixture:\n%s", out.String())
			}
		})
	}
}

func TestEncodeIsStable(t *testing.T) {
	t.Parallel()
	ix := rawIndex(t)
	ix.Files[0], ix.Files[3] = ix.Files[3], ix.Files[0]
	ix.Symbols[0], ix.Symbols[5] = ix.Symbols[5], ix.Symbols[0]
	ix.Calls[0], ix.Calls[2] = ix.Calls[2], ix.Calls[0]
	ix.Indexers, ix.Errors = nil, nil
	var a, b bytes.Buffer
	if err := ix.Encode(&a); err != nil {
		t.Fatal(err)
	}
	if err := ix.Encode(&b); err != nil {
		t.Fatal(err)
	}
	if a.String() != b.String() {
		t.Error("two encodes give different bytes")
	}
	if !strings.Contains(a.String(), `"indexers":[]`) || strings.Contains(a.String(), `"errors"`) {
		t.Errorf("empty arrays: %s", a.String())
	}
	if _, err := Decode(&a); err != nil {
		t.Errorf("decode of sorted output: %v", err)
	}
}

func TestDecodeErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, in string
		want     error
	}{
		{"newer schema", `{"schema": 3, "future": {"x": 1}}`, ErrSchema},
		{"older schema", `{"schema": 1, "future": {"x": 1}}`, ErrOldSchema},
		{"schema zero", `{"schema": 0}`, ErrInvalid},
		{"bad json", `{"schema": 2`, ErrInvalid},
		{"wrong type", `{"schema": 2, "files": 3}`, ErrInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := Decode(strings.NewReader(tc.in)); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestDecodeNewerSchema(t *testing.T) {
	t.Parallel()
	b := bytes.Replace(fixtureBytes(t, "index/minimal.json"), []byte(`"schema": 2`), []byte(`"schema": 3`), 1)
	if _, err := Decode(bytes.NewReader(b)); !errors.Is(err, ErrSchema) {
		t.Errorf("err = %v, want ErrSchema", err)
	}
}

func TestDecodeOldSchema(t *testing.T) {
	t.Parallel()
	b := bytes.Replace(fixtureBytes(t, "index/minimal.json"), []byte(`"schema": 2`), []byte(`"schema": 1`), 1)
	if _, err := Decode(bytes.NewReader(b)); !errors.Is(err, ErrOldSchema) {
		t.Errorf("schema 1: err = %v, want ErrOldSchema", err)
	}
	b = bytes.Replace(b, []byte(`"schema": 1`), []byte(`"schema": 0`), 1)
	if _, err := Decode(bytes.NewReader(b)); !errors.Is(err, ErrInvalid) {
		t.Errorf("schema 0: err = %v, want ErrInvalid", err)
	}
}

func TestIndexEntriesTables(t *testing.T) {
	t.Parallel()
	ix := entriesIndex()
	ix.sort()
	if ix.Entries[0].Symbol != "a#A" || ix.Entries[1].Kind != "main" || ix.Tables[0].Name != "jobs" {
		t.Errorf("not sorted: %+v %+v", ix.Entries, ix.Tables)
	}
	if err := ix.Validate(); err != nil {
		t.Fatal(err)
	}
	c := ix.Clone()
	c.Tables[0].Columns[0] = "x"
	c.Tables[0].Indexes[0].Columns[0] = "x"
	if ix.Tables[0].Columns[0] != "id" || ix.Tables[0].Indexes[0].Columns[0] != "id" {
		t.Error("Clone shares the columns")
	}
	var buf bytes.Buffer
	if err := ix.Encode(&buf); err != nil {
		t.Fatal(err)
	}
	back, err := Decode(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back.Entries, ix.Entries) || !reflect.DeepEqual(back.Tables, ix.Tables) {
		t.Errorf("round trip: %+v %+v", back.Entries, back.Tables)
	}
	bad := entriesIndex()
	bad.Entries = append(bad.Entries, Entry{Symbol: "a#Gone", Kind: "main", File: "z.go", Line: 1})
	bad.sort()
	if err := bad.Validate(); !errors.Is(err, ErrInvalid) {
		t.Errorf("unknown entry symbol: err = %v, want ErrInvalid", err)
	}
}

func TestDecodeIgnoresUnknownFields(t *testing.T) {
	t.Parallel()
	b := bytes.Replace(fixtureBytes(t, "index/minimal.json"), []byte(`"kind": "commit",`), []byte(`"kind": "commit", "later": [1],`), 1)
	if _, err := Decode(bytes.NewReader(b)); err != nil {
		t.Errorf("unknown field: %v", err)
	}
}

func TestValidate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		edit func(ix *Index)
	}{
		{"duplicate symbol id", func(ix *Index) { ix.Symbols[1].ID = ix.Symbols[0].ID }},
		{"unsorted symbols", func(ix *Index) { ix.Symbols[0], ix.Symbols[1] = ix.Symbols[1], ix.Symbols[0] }},
		{"call to unknown id", func(ix *Index) { ix.Calls[0].To = "events#Missing" }},
		{"call from unknown id", func(ix *Index) { ix.Calls[0].From = "events#Missing" }},
		{"unknown section parent", func(ix *Index) { ix.Sections[1].Parent = "Nowhere" }},
		{"file with unknown section", func(ix *Index) { ix.Files[0].Section = "Nowhere" }},
		{"symbol with unknown section", func(ix *Index) { ix.Symbols[0].Section = "Nowhere" }},
		{"unsorted files", func(ix *Index) { ix.Files[0], ix.Files[1] = ix.Files[1], ix.Files[0] }},
		{"duplicate file", func(ix *Index) { ix.Files[1].Path = ix.Files[0].Path }},
		{"unsorted sections", func(ix *Index) { ix.Sections[1], ix.Sections[2] = ix.Sections[2], ix.Sections[1] }},
		{"unsorted calls", func(ix *Index) { ix.Calls[0], ix.Calls[1] = ix.Calls[1], ix.Calls[0] }},
		{"duplicate call", func(ix *Index) { ix.Calls[1] = ix.Calls[0] }},
		{"wrong schema", func(ix *Index) { ix.Schema = 0 }},
	}
	if err := rawIndex(t).Validate(); err != nil {
		t.Fatalf("the fixture must be valid: %v", err)
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ix := rawIndex(t)
			tc.edit(ix)
			if err := ix.Validate(); !errors.Is(err, ErrInvalid) {
				t.Errorf("err = %v, want ErrInvalid", err)
			}
		})
	}
}

func TestSymbolAt(t *testing.T) {
	t.Parallel()
	ix := &Index{Symbols: []Symbol{
		{ID: "p#Outer", File: "p/a.go", Lines: [2]int{8, 30}},
		{ID: "p#Outer.Inner", File: "p/a.go", Lines: [2]int{10, 12}},
		{ID: "p#Other", File: "p/b.go", Lines: [2]int{1, 5}},
	}}
	ix.link()
	tests := []struct {
		name, file string
		line       int
		want       string
	}{
		{"inside the outer range", "p/a.go", 20, "p#Outer"},
		{"smallest range wins", "p/a.go", 11, "p#Outer.Inner"},
		{"first line of a range", "p/a.go", 10, "p#Outer.Inner"},
		{"last line of a range", "p/a.go", 12, "p#Outer.Inner"},
		{"first line of the outer range", "p/a.go", 8, "p#Outer"},
		{"last line of the outer range", "p/a.go", 30, "p#Outer"},
		{"before every range", "p/a.go", 7, ""},
		{"after every range", "p/a.go", 31, ""},
		{"other file", "p/b.go", 3, "p#Other"},
		{"unknown file", "p/c.go", 3, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s, ok := ix.SymbolAt(tc.file, tc.line)
			if ok != (tc.want != "") || s.ID != tc.want {
				t.Errorf("got %q, %v; want %q", s.ID, ok, tc.want)
			}
		})
	}
}

func TestLookups(t *testing.T) {
	t.Parallel()
	b := fixtureBytes(t, "index/minimal.json")
	ix, err := Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := ix.Symbol("events#Retention.Run"); !ok || s.Recv != "Retention" {
		t.Errorf("Symbol = %+v, %v", s, ok)
	}
	if _, ok := ix.Symbol("events#Nope"); ok {
		t.Error("unknown symbol found")
	}
	var ids []string
	for _, s := range ix.SymbolsIn("store/store.go") {
		ids = append(ids, s.ID)
	}
	if want := []string{"store#Appender", "store#Appender.Append", "store#SQLStore.Append"}; !reflect.DeepEqual(ids, want) {
		t.Errorf("SymbolsIn = %v, want %v", ids, want)
	}
	if got := ix.Callers("events#Retention.Run"); len(got) != 1 || got[0].From != "events#TestRetentionKeepsNew" {
		t.Errorf("Callers = %+v", got)
	}
	if got := ix.Callees("store#Appender.Append"); len(got) != 1 || got[0].Via != "impl" {
		t.Errorf("Callees = %+v", got)
	}
	if got := ix.Callees("store#SQLStore.Append"); len(got) != 0 {
		t.Errorf("Callees of a leaf = %+v", got)
	}
	if s, ok := ix.Section("Events"); !ok || s.Kind != "core" {
		t.Errorf("Section = %+v, %v", s, ok)
	}
	if _, ok := ix.Section("Nope"); ok {
		t.Error("unknown section found")
	}
}

func TestClone(t *testing.T) {
	t.Parallel()
	ix, err := Decode(bytes.NewReader(fixtureBytes(t, "index/minimal.json")))
	if err != nil {
		t.Fatal(err)
	}
	ix.Symbols[1].Facts[0].Cols = []string{"t.a"}
	c := ix.Clone()
	if !reflect.DeepEqual(ix.Symbols, c.Symbols) || !reflect.DeepEqual(ix.Calls, c.Calls) {
		t.Fatal("clone differs")
	}
	c.Symbols[1].Facts[0].Cols[0] = "changed"
	c.Symbols[1].Facts[0].Value = "changed"
	c.Symbols[1].Tests[0] = "changed"
	c.Symbols[3].Methods[0] = "changed"
	c.Files[0].Path = "changed"
	c.Calls[0].Count = 9
	if ix.Symbols[1].Facts[0].Value == "changed" || ix.Symbols[1].Facts[0].Cols[0] == "changed" || ix.Symbols[1].Tests[0] == "changed" ||
		ix.Symbols[3].Methods[0] == "changed" || ix.Files[0].Path == "changed" || ix.Calls[0].Count == 9 {
		t.Error("the clone shares data with the original")
	}
	if got := c.Callers("store#Appender.Append"); len(got) != 1 || got[0].Count != 9 {
		t.Errorf("the clone lookups do not use the clone data: %+v", got)
	}
}

func TestSortFacts(t *testing.T) {
	t.Parallel()
	join := func(line int, cols ...string) Fact {
		return Fact{Kind: "join", Value: "orders", Line: line, Src: "static", Cols: cols}
	}
	scan := Fact{Kind: "scan", Value: "users", Line: 1, Src: "static", Flags: []string{"fn-on-filter"}}
	in := []Fact{join(2, "orders.id"), scan, join(2, "orders.id"), join(2, "orders.uid"), {Kind: "scan", Value: "users", Line: 1, Src: "static"}, scan}
	got := SortFacts(in)
	want := []Fact{scan, {Kind: "scan", Value: "users", Line: 1, Src: "static"}, scan, join(2, "orders.id"), join(2, "orders.uid")}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SortFacts =\n%+v\nwant\n%+v", got, want)
	}
}

func TestTableKey(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		`"Sales"."Orders"`: "orders", "`orders`": "orders", "[dbo].[Orders]": "orders", "db.s.T": "t",
		`"a.b"`: "a.b", "users": "users", "": "",
	}
	for in, want := range tests {
		if got := TableKey(in); got != want {
			t.Errorf("TableKey(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIndexTable(t *testing.T) {
	t.Parallel()
	ix := &Index{Tables: []Table{
		{Name: "orders", File: "002.sql", Line: 1, Indexes: []TableIndex{{Name: "orders_uid", Columns: []string{"uid"}, File: "002.sql", Line: 1}}},
		{Name: `"Sales"."Orders"`, Kind: "table", File: "001.sql", Line: 3, Symbol: "001.sql#001", Columns: []string{"id", "uid"},
			Indexes: []TableIndex{{Name: "primary", Columns: []string{"id"}, Unique: true, File: "001.sql", Line: 3}}},
		{Name: "Orders", Kind: "view", File: "003.sql", Line: 1, Columns: []string{"uid", "total"}},
		{Name: "users", Kind: "table", File: "001.sql", Line: 9},
	}}
	got, ok := ix.Table("ORDERS")
	want := Table{
		Name: `"Sales"."Orders"`, Kind: "table", File: "001.sql", Line: 3, Symbol: "001.sql#001", Columns: []string{"id", "uid", "total"},
		Indexes: []TableIndex{
			{Name: "orders_uid", Columns: []string{"uid"}, File: "002.sql", Line: 1},
			{Name: "primary", Columns: []string{"id"}, Unique: true, File: "001.sql", Line: 3},
		},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("Table = %+v, %v\nwant %+v", got, ok, want)
	}
	if _, ok := ix.Table("nope"); ok {
		t.Error("an unknown table gives true")
	}
}

func TestEntryLabel(t *testing.T) {
	t.Parallel()
	ix := marksIndex(fn("m#weekly_report", "m/x.yml"), fn("a#Run", "a/a.go"))
	for _, tc := range []struct {
		e    Entry
		want string
	}{
		{Entry{Symbol: "a#Run", Kind: "http", Method: "POST", Route: "/orders"}, "POST /orders"},
		{Entry{Symbol: "a#Run", Kind: "http", Route: "/x"}, "/x"},
		{Entry{Symbol: "a#Run", Kind: "main"}, "main"},
		{Entry{Symbol: "m#weekly_report", Kind: "exposure"}, "exposure weekly_report"},
		{Entry{Symbol: "m#gone", Kind: "page"}, "page"},
	} {
		if got := ix.EntryLabel(tc.e); got != tc.want {
			t.Errorf("EntryLabel(%+v) = %q, want %q", tc.e, got, tc.want)
		}
	}
}

func TestEntryBadge(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		e    Entry
		want string
	}{
		{Entry{Kind: "http", Method: "POST", Route: "/orders"}, "POST /orders"},
		{Entry{Kind: "http", Route: "/x"}, "/x"},
		{Entry{Kind: "main"}, "main"},
		{Entry{Kind: "exposure"}, "exposure"},
		{Entry{Kind: "page"}, "page"},
	} {
		if got := tc.e.Badge(); got != tc.want {
			t.Errorf("Badge(%+v) = %q, want %q", tc.e, got, tc.want)
		}
	}
}

func fixtureBytes(t *testing.T, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "fixtures", rel))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// rawIndex decodes the minimal fixture with no checks, so a test can break it.
func rawIndex(t *testing.T) *Index {
	t.Helper()
	var ix Index
	if err := json.Unmarshal(fixtureBytes(t, "index/minimal.json"), &ix); err != nil {
		t.Fatal(err)
	}
	return &ix
}

func asAny(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// entriesIndex has unsorted entries and tables.
func entriesIndex() *Index {
	ix := &Index{
		Schema: SchemaVersion, Kind: "commit", Commit: "c", Lens: "folder", Sections: []Section{{ID: ".", Name: "r"}},
		Symbols: []Symbol{
			{ID: "a#A", Kind: "func", File: "a/a.go", Lines: [2]int{1, 2}, Section: "."},
			{ID: "a#B", Kind: "func", File: "a/a.go", Lines: [2]int{3, 4}, Section: "."},
		},
		Entries: []Entry{
			{Symbol: "a#B", Kind: "main", File: "a/a.go", Line: 3},
			{Symbol: "a#A", Kind: "http", Method: "GET", Route: "/x", File: "a/a.go", Line: 1},
		},
		Tables: []Table{
			{Name: "runs", Kind: "table", File: "s.sql", Line: 1},
			{Name: "jobs", Kind: "view", File: "s.sql", Line: 9, Columns: []string{"id"}, Indexes: []TableIndex{{Name: "i", Columns: []string{"id"}, File: "s.sql", Line: 12}}},
		},
	}
	ix.link()
	return ix
}
