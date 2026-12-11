package app

import "example.com/calls/shapes"

// Run calls the other package.
func Run() int {
	return shapes.Total([]shapes.Shape{shapes.Square{Side: 2}}) + helper()
}

func helper() int { return 1 }
