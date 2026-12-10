package codemap

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type layoutFixture struct {
	Schema int          `json:"schema"`
	Name   string       `json:"name"`
	Input  LayoutInput  `json:"input"`
	Want   LayoutOutput `json:"want"`
}

// format writes the fixture with one item and one rectangle on each line.
func (f layoutFixture) format() []byte {
	var b bytes.Buffer
	line := func(v any) string {
		j, _ := json.Marshal(v)
		return string(j)
	}
	fmt.Fprintf(&b, "{\n  \"schema\": %d,\n  \"name\": %s,\n  \"input\": {\n    \"aspect\": %s,\n    \"items\": [\n", f.Schema, line(f.Name), line(f.Input.Aspect))
	for i, it := range f.Input.Items {
		fmt.Fprintf(&b, "      %s%s\n", line(it), comma(i, len(f.Input.Items)))
	}
	b.WriteString("    ]\n  },\n  \"want\": {\n    \"rects\": [\n")
	for i, r := range f.Want.Rects {
		fmt.Fprintf(&b, "      %s%s\n", line(r), comma(i, len(f.Want.Rects)))
	}
	b.WriteString("    ]\n  }\n}\n")
	return b.Bytes()
}

func TestLayoutFixtures(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "fixtures", "layout", "*.json"))
	if err != nil || len(files) < 7 {
		t.Fatalf("layout fixtures = %v, %v", files, err)
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			var fx layoutFixture
			if err := json.Unmarshal(b, &fx); err != nil {
				t.Fatal(err)
			}
			got, err := Squarify(fx.Input)
			if err != nil {
				t.Fatal(err)
			}
			if *update {
				fx.Want = got
				if err := os.WriteFile(f, fx.format(), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			assertRects(t, got.Rects, fx.Want.Rects)
		})
	}
}

// TestSquarifyBruls checks the 6 x 4 example of the paper by hand.
// The first row holds the two items of value 6. It is a column on the left half (width 3 of 6).
func TestSquarifyBruls(t *testing.T) {
	t.Parallel()
	in := LayoutInput{Aspect: 1.5, Items: []LayoutItem{
		{"g", 1}, {"a", 6}, {"f", 2}, {"b", 6}, {"c", 4}, {"e", 2}, {"d", 3},
	}}
	got, err := Squarify(in)
	if err != nil {
		t.Fatal(err)
	}
	third := 1.0 / 3
	want := []Rect{
		{"a", 0, 0, 0.5, 0.5},
		{"b", 0, 0.5, 0.5, 0.5},
		{"c", 0.5, 0, 4 / 7.0 * 0.5, 7 * third / 4},
		{"d", 0.5 + 4/7.0*0.5, 0, 3 / 7.0 * 0.5, 7 * third / 4},
		{"e", 0.5, 7 * third / 4, 0.2, 1 - 7*third/4},
		{"f", 0.7, 7 * third / 4, 0.2, 1 - 7*third/4},
		{"g", 0.9, 7 * third / 4, 0.1, 1 - 7*third/4},
	}
	assertRects(t, got.Rects, want)
}

func TestSquarifyEdgeCases(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		in    LayoutInput
		err   error
		rects int
	}{
		{"no items", LayoutInput{Aspect: 1}, nil, 0},
		{"all zero", LayoutInput{Aspect: 1, Items: []LayoutItem{{"a", 0}, {"b", 0}}}, nil, 0},
		{"one item", LayoutInput{Aspect: 3, Items: []LayoutItem{{"a", 7}}}, nil, 1},
		{"aspect zero", LayoutInput{Aspect: 0, Items: []LayoutItem{{"a", 1}}}, ErrInvalid, 0},
		{"aspect negative", LayoutInput{Aspect: -1}, ErrInvalid, 0},
		{"aspect NaN", LayoutInput{Aspect: math.NaN()}, ErrInvalid, 0},
		{"negative value", LayoutInput{Aspect: 1, Items: []LayoutItem{{"a", -1}}}, ErrInvalid, 0},
		{"NaN value", LayoutInput{Aspect: 1, Items: []LayoutItem{{"a", math.NaN()}}}, ErrInvalid, 0},
		{"infinite value", LayoutInput{Aspect: 1, Items: []LayoutItem{{"a", math.Inf(1)}}}, ErrInvalid, 0},
		{"sum overflows", LayoutInput{Aspect: 1, Items: []LayoutItem{{"a", math.MaxFloat64}, {"b", math.MaxFloat64}}}, ErrInvalid, 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := Squarify(tc.in)
			if !errors.Is(err, tc.err) {
				t.Fatalf("err = %v, want %v", err, tc.err)
			}
			if err != nil {
				return
			}
			if out.Rects == nil || len(out.Rects) != tc.rects {
				t.Errorf("rects = %v, want %d (non-nil)", out.Rects, tc.rects)
			}
		})
	}
}

func TestSquarifyOneItemFillsArea(t *testing.T) {
	t.Parallel()
	out, err := Squarify(LayoutInput{Aspect: 2.5, Items: []LayoutItem{{"a", 4}}})
	if err != nil {
		t.Fatal(err)
	}
	assertRects(t, out.Rects, []Rect{{"a", 0, 0, 1, 1}})
}

func TestSquarifyAreas(t *testing.T) {
	t.Parallel()
	for _, aspect := range []float64{0.25, 1, 1.78, 4} {
		in := LayoutInput{Aspect: aspect}
		total := 0.0
		for i := 1; i <= 25; i++ {
			v := float64((i*37)%19 + 1)
			in.Items = append(in.Items, LayoutItem{fmt.Sprintf("i%02d", i), v})
			total += v
		}
		out, err := Squarify(in)
		if err != nil {
			t.Fatal(err)
		}
		sum := 0.0
		for _, r := range out.Rects {
			sum += r.W * r.H
		}
		if math.Abs(sum-1) > 1e-9 {
			t.Errorf("aspect %v: area sum = %v", aspect, sum)
		}
		for _, r := range out.Rects {
			if r.X < -1e-9 || r.Y < -1e-9 || r.X+r.W > 1+1e-9 || r.Y+r.H > 1+1e-9 {
				t.Errorf("aspect %v: %+v is outside the unit square", aspect, r)
			}
		}
	}
}

func comma(i, n int) string {
	if i < n-1 {
		return ","
	}
	return ""
}

func assertRects(t *testing.T, got, want []Rect) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d rects, want %d", len(got), len(want))
	}
	near := func(a, b float64) bool { return math.Abs(a-b) <= 1e-9 }
	for i := range want {
		g, w := got[i], want[i]
		if g.ID != w.ID || !near(g.X, w.X) || !near(g.Y, w.Y) || !near(g.W, w.W) || !near(g.H, w.H) {
			t.Errorf("rect %d = %+v, want %+v", i, g, w)
		}
	}
}
