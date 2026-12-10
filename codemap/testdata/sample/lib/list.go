package lib

// List holds items.
type List[T any] struct{ items []T }

// Add appends x.
func (l *List[T]) Add(x T) { l.items = append(l.items, x) }

// Len gives the number of items.
func (l *List[T]) Len() int { return len(l.items) }
