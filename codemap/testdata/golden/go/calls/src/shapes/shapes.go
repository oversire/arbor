package shapes

// Shape has an area.
type Shape interface {
	Area() int
}

// Square is a shape.
type Square struct{ Side int }

// Area gives the area of the square.
func (s Square) Area() int { return s.Side * s.Side }

// Total adds the areas through the interface.
func Total(list []Shape) int {
	n := 0
	for _, s := range list {
		n += s.Area()
	}
	return n
}
