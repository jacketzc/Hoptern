package main

import "slices"

// Move a complete source block to the far side of the target block.
// The two half-open ranges are disjoint and may have different lengths.
func moveStripBlock[T any](tabs []T, i, j, left, right int) {
	if i < left {
		slices.Reverse(tabs[i:j])
		slices.Reverse(tabs[j:right])
		slices.Reverse(tabs[i:right])
	} else {
		slices.Reverse(tabs[left:i])
		slices.Reverse(tabs[i:j])
		slices.Reverse(tabs[left:j])
	}
}

// Preserve a usable close target on the selected tab even in a narrow strip.
func tabWidths(space float32, count int) (active, other float32) {
	if count < 1 || space <= 0 {
		return 0, 0
	}
	equal := min(float32(200), space/float32(count))
	if count == 1 || equal >= 76 {
		return equal, equal
	}
	active = min(float32(76), space*.6)
	return active, (space - active) / float32(count-1)
}

const (
	stripGap       = 4
	headerSize     = 28
	maxHeaderWidth = 132
)

// A zero width leaves the item in All tabs only. An expanded header
// travels with its first visible member, even if that isn't the first
// member in tab order. A folded group needs only its own header.
func stripWidths(space float32, items []stripItem, active int, gap float32) []float32 {
	widths := make([]float32, len(items))
	if len(items) == 0 || space <= 0 {
		return widths
	}
	if active < 0 {
		active = 0
		if items[0].end > 1 {
			active = 1
		}
	}
	room := space
	start := items[active].start
	if active != start && room >= headerSize+gap+48 {
		widths[start] = headerSize
		room -= headerSize + gap
	}
	widths[active] = min(76, room)
	if items[active].header != nil {
		widths[active] = min(items[active].preferred, room)
	}
	room -= widths[active]

	for d := 1; d < len(items) && room >= 20+gap; d++ {
		for _, i := range []int{active - d, active + d} {
			if i < 0 || i >= len(items) || widths[i] != 0 {
				continue
			}
			item := items[i]
			cost := float32(20)
			if item.header != nil {
				if item.end > i+1 {
					continue // budgeted by a member
				}
				cost = headerSize
			}
			addHeader := item.start != i && widths[item.start] == 0
			need := cost + gap
			if addHeader {
				need += headerSize + gap
			}
			if room >= need {
				if addHeader {
					widths[item.start] = headerSize
				}
				widths[i] = cost
				room -= need
			}
		}
	}

	// Grow labels only up to their measured width. Give the active
	// group first choice, then share the rest among ordinary tabs.
	grow := func(i int) {
		extra := min(room, items[i].preferred-widths[i])
		widths[i] += extra
		room -= extra
	}
	if items[start].header != nil && widths[start] > 0 {
		grow(start)
	}
	ntabs := 0
	var available float32
	for i, width := range widths {
		if width == 0 {
			continue
		}
		if items[i].header == nil {
			ntabs++
			available += width
		} else if i != start {
			grow(i)
		}
	}
	available += room
	current, other := tabWidths(available, ntabs)
	if items[active].header != nil && ntabs > 0 {
		other = min(200, available/float32(ntabs))
	}
	for i, width := range widths {
		if width > 0 && items[i].header == nil {
			widths[i] = other
			if i == active {
				widths[i] = current
			}
		}
	}
	return widths
}
