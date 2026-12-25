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
	stripGap    = 4
	headerWidth = 104
)

// Reserve the active item, then its nearest neighbors. A zero width
// leaves an item in All tabs only. Headers include the disclosure button.
func stripWidths(space float32, headers []bool, active int, gap float32) []float32 {
	widths := make([]float32, len(headers))
	if len(headers) == 0 || space <= 0 {
		return widths
	}
	active = max(0, active)
	widths[active] = min(76, space)
	room := space - widths[active]
	for d := 1; d < len(headers) && room >= 20+gap; d++ {
		for _, i := range []int{active - d, active + d} {
			if i < 0 || i >= len(headers) {
				continue
			}
			cost := float32(20)
			if headers[i] {
				cost = 32
			}
			if room >= cost+gap {
				widths[i] = cost
				room -= cost + gap
			}
		}
	}

	nheaders, ntabs := 0, 0
	for i, w := range widths {
		if w == 0 {
			continue
		}
		if headers[i] {
			nheaders++
		} else {
			ntabs++
		}
	}
	// Redistribute the remaining space uniformly so a focus change does
	// not shift the headers when all labels fit.
	if nheaders+ntabs == 1 {
		widths[active] = min(200, space)
		return widths
	}
	available := space - gap*float32(nheaders+ntabs-1)
	if nheaders > 0 {
		reserve := float32(20 * ntabs)
		if !headers[active] {
			reserve += 56
		}
		hw := min(float32(headerWidth), (available-reserve)/float32(nheaders))
		keepActive := headers[active] && nheaders > 1 && hw < 76
		if keepActive {
			available -= widths[active]
			hw = (available - reserve) / float32(nheaders-1)
		}
		for i, w := range widths {
			if w > 0 && headers[i] && !(i == active && keepActive) {
				widths[i] = hw
				available -= hw
			}
		}
	}
	current, other := tabWidths(available, ntabs)
	if headers[active] && ntabs > 0 {
		other = min(200, available/float32(ntabs))
	}
	for i, w := range widths {
		if w == 0 || headers[i] {
			continue
		}
		widths[i] = other
		if i == active {
			widths[i] = current
		}
	}
	return widths
}
