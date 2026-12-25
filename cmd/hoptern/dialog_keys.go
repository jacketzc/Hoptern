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

type ownedPress struct {
	navigation ui.Element // repeats are allowed within this dialog only
	resumed    bool       // GTK evidence after its repeat tracker reset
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
	if press := k.owned[key]; press != nil {
		if down && (repeat || press.resumed) {
			press.resumed = false
			return !modal || !press.navigation.Valid()
		}
		delete(k.owned, key)
		if !down {
			return !modal || key != ui.KeySpace && !press.navigation.Valid()
		}
	}
	if modal && down {
		switch key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyTab:
			k.own(key).navigation = k.panel
		case ui.KeyEscape, ui.KeySpace:
			if key == ui.KeyEscape || !c.FocusTakesText() {
				k.own(key)
				return repeat
			}
		}
	}
	return false
}

func (k *enterKeys) own(key ui.Key) *ownedPress {
	if k.owned == nil {
		k.owned = make(map[ui.Key]*ownedPress)
	}
	press := &ownedPress{}
	k.owned[key] = press
	return press
}
