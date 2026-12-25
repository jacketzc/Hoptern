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

// Call from each Dialog or DialogFor builder. A nested dialog leaves
// its parent mounted, so validity alone cannot identify the active panel.
func (a *app) trackDialogPanel(panel ui.Element) {
	k := &a.terminalEnter
	parent := k.panel
	k.panel = panel
	ui.OnCleanup(func() {
		if k.panel == panel {
			k.panel = parent
		}
	})
}

type ownedPress struct {
	code       ui.KeyCode
	navigation ui.Element // repeats are allowed within this dialog only
	resumed    bool       // GTK evidence after its repeat tracker reset
}

// A modal can disappear on key-down (even on a text field's submit).
// Give MyGo the first event, but keep its repeats and release away from
// the next modal or terminal. Space activates on release in MyGo.
func (k *enterKeys) captureKey(c *ui.Context, key ui.Key, code ui.KeyCode, down, repeat bool) bool {
	if down {
		// Window shortcuts run synchronously but receive only the binding.
		k.lastDown = ui.KeyEvent{Key: key, Code: code}
	} else {
		k.lastDown = ui.KeyEvent{}
	}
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
	if owner, press := k.pressFor(key, code); press != nil {
		navigating := modal && press.navigation == k.panel && press.navigation.Valid()
		if down && (repeat || press.resumed) {
			press.resumed = false
			return !navigating
		}
		delete(k.owned, owner)
		if !down {
			return !navigating && (!modal || owner != ui.KeySpace)
		}
	}
	if modal && down {
		switch key {
		case ui.KeyLeft, ui.KeyRight, ui.KeyTab:
			k.own(key, code).navigation = k.panel
		case ui.KeyEscape, ui.KeySpace:
			if key == ui.KeyEscape || !c.FocusTakesText() {
				k.own(key, code)
				return repeat
			}
		}
	}
	return false
}

// A layout or modifier change can rename a held key. Code-less events
// (including synthetic releases) still match by logical key.
func (k *enterKeys) pressFor(key ui.Key, code ui.KeyCode) (ui.Key, *ownedPress) {
	if code != ui.CodeUnknown {
		for owner, press := range k.owned {
			if press.code == code {
				return owner, press
			}
		}
	}
	if press := k.owned[key]; press != nil && (code == ui.CodeUnknown || press.code == ui.CodeUnknown) {
		return key, press
	}
	return key, nil
}

func (k *enterKeys) own(key ui.Key, code ui.KeyCode) *ownedPress {
	if k.owned == nil {
		k.owned = make(map[ui.Key]*ownedPress)
	}
	press := &ownedPress{code: code}
	k.owned[key] = press
	return press
}
