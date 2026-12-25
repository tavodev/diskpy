// Package treemap computes squarified treemap layouts (Bruls, Huizing, van Wijk).
package treemap

// Rect is an axis-aligned rectangle.
type Rect struct{ X, Y, W, H float64 }

// Contains reports whether the point lies inside r.
func (r Rect) Contains(x, y float64) bool {
	return x >= r.X && x < r.X+r.W && y >= r.Y && y < r.Y+r.H
}

// Squarify splits r into one rectangle per value, with areas proportional to
// the values. Values must be sorted in descending order; the result has the
// same length and order. Zero or negative values get an empty rectangle.
func Squarify(values []float64, r Rect) []Rect {
	out := make([]Rect, len(values))
	var total float64
	for _, v := range values {
		if v > 0 {
			total += v
		}
	}
	Walk(values, func(v float64) float64 { return v }, total, r, 0, func(i int, rect Rect) bool {
		out[i] = rect
		return true
	})
	return out
}

// Walk visits rectangles for items sorted by descending weight. total is the
// sum of positive weights. minArea skips rectangles too small to draw without
// rescaling the others. Returning false from visit stops the layout.
func Walk[T any](items []T, weight func(T) float64, total float64, r Rect, minArea float64, visit func(int, Rect) bool) {
	if total <= 0 || r.W <= 0 || r.H <= 0 {
		return
	}

	scale := r.W * r.H / total
	start := -1
	end := len(items)
	var sum, smallest, largest float64
	side2 := shorterSideSquared(r)
	for i, item := range items {
		v := weight(item)
		if v <= 0 {
			end = i
			break
		}
		a := v * scale
		if start >= 0 {
			lo, hi := min(smallest, a), max(largest, a)
			if worst(sum+a, lo, hi, side2) <= worst(sum, smallest, largest, side2) {
				sum, smallest, largest = sum+a, lo, hi
				continue
			}
			var more bool
			r, more = layoutRow(items, weight, start, i, sum, scale, minArea, r, visit)
			if !more {
				return
			}
			side2 = shorterSideSquared(r)
		}
		if a < minArea {
			return // the rest of the sorted items are also too small
		}
		start, sum, smallest, largest = i, a, a, a
	}
	if start >= 0 {
		layoutRow(items, weight, start, end, sum, scale, minArea, r, visit)
	}
}

func shorterSideSquared(r Rect) float64 {
	side := min(r.W, r.H)
	return side * side
}

// worst computes a row's highest aspect ratio from its running statistics.
func worst(sum, smallest, largest, side2 float64) float64 {
	s2 := sum * sum
	return max(side2*largest/s2, s2/(side2*smallest))
}

// layoutRow places row along the shorter side of r and returns the remaining space.
func layoutRow[T any](items []T, weight func(T) float64, start, end int, sum, scale, minArea float64, r Rect, visit func(int, Rect) bool) (Rect, bool) {
	if r.W >= r.H {
		w := sum / r.H
		y := r.Y
		for i := start; i < end; i++ {
			a := weight(items[i]) * scale
			h := a / w
			if a >= minArea && !visit(i, Rect{r.X, y, w, h}) {
				return r, false
			}
			y += h
		}
		return Rect{r.X + w, r.Y, r.W - w, r.H}, true
	}
	h := sum / r.W
	x := r.X
	for i := start; i < end; i++ {
		a := weight(items[i]) * scale
		w := a / h
		if a >= minArea && !visit(i, Rect{x, r.Y, w, h}) {
			return r, false
		}
		x += w
	}
	return Rect{r.X, r.Y + h, r.W, r.H - h}, true
}
