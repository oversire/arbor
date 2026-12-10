package codemap

import (
	"cmp"
	"math"
	"slices"
	"strings"
)

type LayoutItem struct {
	ID    string  `json:"id"`
	Value float64 `json:"value"`
}

// LayoutInput is a list of weighted items. Aspect is width / height.
type LayoutInput struct {
	Aspect float64      `json:"aspect"`
	Items  []LayoutItem `json:"items"`
}

// Rect is a normalized rectangle: X and W are fractions of the width, Y and H of the height.
type Rect struct {
	ID string  `json:"id"`
	X  float64 `json:"x"`
	Y  float64 `json:"y"`
	W  float64 `json:"w"`
	H  float64 `json:"h"`
}

type LayoutOutput struct {
	Rects []Rect `json:"rects"`
}

// tiler holds the state of one squarified layout. The free space is x, y, w, h.
type tiler struct {
	width, height float64
	items         []LayoutItem
	area          []float64
	x, y, w, h    float64
	rects         []Rect
}

// Squarify lays out the items with the squarified treemap of Bruls, Huizing and van Wijk.
// It is the reference for the TypeScript and Swift ports: keep the order of operations.
// Items with value 0 get no rectangle. The rectangles follow the order of value (high first), then ID.
func Squarify(in LayoutInput) (LayoutOutput, error) {
	if !(in.Aspect > 0) || math.IsInf(in.Aspect, 0) {
		return LayoutOutput{}, invalidf("aspect %v must be more than 0", in.Aspect)
	}
	items := make([]LayoutItem, 0, len(in.Items))
	for _, it := range in.Items {
		if math.IsNaN(it.Value) || math.IsInf(it.Value, 0) || it.Value < 0 {
			return LayoutOutput{}, invalidf("item %q has value %v", it.ID, it.Value)
		}
		if it.Value > 0 {
			items = append(items, it)
		}
	}
	slices.SortFunc(items, func(a, b LayoutItem) int {
		return cmp.Or(cmp.Compare(b.Value, a.Value), strings.Compare(a.ID, b.ID))
	})
	total := 0.0
	for _, it := range items {
		total += it.Value
	}
	if math.IsInf(total, 0) {
		return LayoutOutput{}, invalidf("the sum of the values overflows")
	}
	if total == 0 {
		return LayoutOutput{Rects: []Rect{}}, nil
	}
	t := newTiler(in.Aspect, items, total)
	t.run()
	return LayoutOutput{Rects: t.rects}, nil
}

func newTiler(aspect float64, items []LayoutItem, total float64) *tiler {
	t := &tiler{width: aspect, height: 1, items: items, w: aspect, h: 1, rects: make([]Rect, 0, len(items))}
	scale := t.width * t.height / total
	t.area = make([]float64, len(items))
	for i, it := range items {
		t.area[i] = it.Value * scale
	}
	return t
}

func (t *tiler) run() {
	for i := 0; i < len(t.items); {
		j := t.rowEnd(i, min(t.w, t.h))
		t.emitRow(i, j)
		i = j
	}
	for i := range t.rects {
		t.rects[i].X /= t.width
		t.rects[i].W /= t.width
	}
}

// rowEnd returns the end of the row that starts at i. A row grows while its worst aspect ratio does not get worse.
func (t *tiler) rowEnd(i int, side float64) int {
	sum, hi, lo := t.area[i], t.area[i], t.area[i]
	cur := worst(sum, hi, lo, side)
	j := i + 1
	for j < len(t.area) {
		a := t.area[j]
		next := worst(sum+a, max(hi, a), min(lo, a), side)
		if next <= cur {
			sum, hi, lo, cur = sum+a, max(hi, a), min(lo, a), next
			j++
			continue
		}
		break
	}
	return j
}

// emitRow places the items i..j-1 along the short side of the free space.
func (t *tiler) emitRow(i, j int) {
	s := 0.0
	for k := i; k < j; k++ {
		s += t.area[k]
	}
	if t.w >= t.h {
		cw, cy := s/t.h, t.y
		for k := i; k < j; k++ {
			rh := t.area[k] / cw
			t.rects = append(t.rects, Rect{ID: t.items[k].ID, X: t.x, Y: cy, W: cw, H: rh})
			cy += rh
		}
		t.x += cw
		t.w = max(0, t.w-cw)
		return
	}
	rh, cx := s/t.w, t.x
	for k := i; k < j; k++ {
		cw := t.area[k] / rh
		t.rects = append(t.rects, Rect{ID: t.items[k].ID, X: cx, Y: t.y, W: cw, H: rh})
		cx += cw
	}
	t.y += rh
	t.h = max(0, t.h-rh)
}

// worst is the worst aspect ratio of a row: max(side² · hi / sum², sum² / (side² · lo)).
func worst(sum, hi, lo, side float64) float64 {
	return max(side*side*hi/(sum*sum), sum*sum/(side*side*lo))
}
