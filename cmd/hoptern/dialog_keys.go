package main

import "github.com/egoist/mygo/ui"

// MyGo groups wrap at the ends and skip hidden and disabled controls.
// Enable grouping just for arrow navigation. A permanent group would
// collapse the whole row into a single Tab stop.
func dialogButtons(row ui.Element) ui.Element {
	return row.OnKey(func(e ui.KeyEvent) bool {
		if e.Mods == 0 && (e.Key == ui.KeyLeft || e.Key == ui.KeyRight) {
			row.FocusGroup(ui.Horizontal)
		} else {
			row.FocusGroup(0)
		}
		return false
	}).OnFocusLeave(func() { row.FocusGroup(0) })
}

// A modal can disappear on key-down (even on a text field's submit).
// Give MyGo the first event, but keep its repeats and release away from
// the next modal or terminal. Space activates on release in MyGo.
func (k *enterKeys) captureKey(c *ui.Context, key ui.Key, code ui.KeyCode, down, repeat bool) bool {
	modal := k.modal != nil && k.modal.Peek()
	if enter := enterFor(key, code); enter != 0 {
		if k.takeKey(enter, down, repeat) {
			return true
		}
		if modal && down {
			k.held |= enter
			k.text = enter
			return repeat
		}
		return false
	}
	if k.owned[key] {
		if down && repeat {
			return true
		}
		delete(k.owned, key)
		if !down {
			return key != ui.KeySpace || !modal
		}
	}
	if modal && down && (key == ui.KeyEscape || key == ui.KeySpace && !c.FocusTakesText()) {
		k.own(key)
		return repeat
	}
	return false
}

func (k *enterKeys) own(key ui.Key) {
	if k.owned == nil {
		k.owned = make(map[ui.Key]bool)
	}
	k.owned[key] = true
}
