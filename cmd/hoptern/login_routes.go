package main

import (
	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
)

// Only a successful Remember transaction links two credential versions.
// Keep the actual transport keys immutable for generation-specific retirement,
// and the original task and edit identities intact for recovery.
func (a *app) publishLogin(saved profile.Data) {
	for _, p := range a.data.Profiles {
		q, ok := saved.Find(p.ID)
		if !ok {
			continue
		}
		old, next := destination(a.data, p), destination(saved, q)
		if old == next {
			continue
		}
		// A saved jump also changes every profile that uses it. Admit only
		// credential additions/replacements, never removal or a route edit.
		updated := old
		if next.CredentialRef != "" {
			updated.CredentialRef = next.CredentialRef
		}
		if next.Jump.CredentialRef != "" {
			updated.Jump.CredentialRef = next.Jump.CredentialRef
		}
		if updated != next {
			continue
		}
		if a.loginRoutes == nil {
			a.loginRoutes = make(map[remote.Target]remote.Target)
		}
		for original, current := range a.loginRoutes {
			if current == old {
				a.loginRoutes[original] = next
			}
		}
		a.loginRoutes[old] = next
	}
	a.data = saved
}

// liveRoute is UI-thread only. Authentication, transport pooling and
// credential publication still compare exact targets and references.
func (a *app) liveRoute(t remote.Target) remote.Target {
	if current, ok := a.loginRoutes[t]; ok {
		return current
	}
	return t
}

func (a *app) sameLiveRoute(x, y remote.Target) bool {
	return x == y || a.liveRoute(x) == a.liveRoute(y)
}

func (a *app) previousRoutes(current remote.Target) []remote.Target {
	var previous []remote.Target
	for old, next := range a.loginRoutes {
		if next == current {
			previous = append(previous, old)
		}
	}
	return previous
}

func (a *app) reconnectTransfers(t remote.Target) {
	current := a.liveRoute(t)
	a.queue.Reconnect(current, a.previousRoutes(current)...)
}
