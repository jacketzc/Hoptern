package main

type paneEdge uint8

const (
	noEdge paneEdge = iota
	paneLeft
	paneRight
	paneTop
	paneBottom
)

// A leaf holds a session identity. Edits copy only the path to the leaf,
// so a proposed move can be sized before changing either group.
type paneTree[T comparable] struct {
	leaf          T
	first, second *paneTree[T]
	vertical      bool
	percent       float32
}

func (p *paneTree[T]) replace(target T, with *paneTree[T]) *paneTree[T] {
	if p.first == nil {
		if p.leaf == target {
			return with
		}
		return p
	}
	q := *p
	q.first = p.first.replace(target, with)
	if q.first == p.first {
		q.second = p.second.replace(target, with)
		if q.second == p.second {
			return p
		}
	}
	if q.first == nil {
		return q.second
	}
	if q.second == nil {
		return q.first
	}
	return &q
}

func (p *paneTree[T]) split(target, source T, edge paneEdge) *paneTree[T] {
	a, b := &paneTree[T]{leaf: target}, &paneTree[T]{leaf: source}
	if edge == paneLeft || edge == paneTop {
		a, b = b, a
	}
	return p.replace(target, &paneTree[T]{
		first: a, second: b, percent: 50, vertical: edge == paneTop || edge == paneBottom,
	})
}

// Return the nearest leaf in the sibling subtree that will fill the hole.
func (p *paneTree[T]) neighbor(target T) (T, bool) {
	if p.first != nil {
		if p.first.first == nil && p.first.leaf == target {
			n := p.second
			for n.first != nil {
				n = n.first
			}
			return n.leaf, true
		}
		if p.second.first == nil && p.second.leaf == target {
			n := p.first
			for n.first != nil {
				n = n.second
			}
			return n.leaf, true
		}
		if t, ok := p.first.neighbor(target); ok {
			return t, true
		}
		return p.second.neighbor(target)
	}
	var zero T
	return zero, false
}

// Use the restored layout, even for a maximized or background group.
// Existing splits may compress when the window shrinks.
func (p *paneTree[T]) fits(w, h, gap float32) bool {
	if w < 240 || h < 120 {
		return false
	}
	if p.first == nil {
		return true
	}
	if p.vertical {
		at := (h - gap) * p.percent / 100
		return p.first.fits(w, at, gap) && p.second.fits(w, h-gap-at, gap)
	}
	at := (w - gap) * p.percent / 100
	return p.first.fits(at, h, gap) && p.second.fits(w-gap-at, h, gap)
}

// The inner half on each axis is a cancellation zone. At corners choose
// the nearer edge relative to the pane's aspect ratio.
func dropEdge(x, y, w, h float32) paneEdge {
	if x < 0 || y < 0 || x >= w || y >= h {
		return noEdge
	}
	x, y = x/w, y/h
	dx, dy := min(x, 1-x), min(y, 1-y)
	if min(dx, dy) > .25 {
		return noEdge
	}
	if dx < dy {
		if x < .5 {
			return paneLeft
		}
		return paneRight
	}
	if y < .5 {
		return paneTop
	}
	return paneBottom
}
