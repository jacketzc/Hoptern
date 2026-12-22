package main

import (
	"context"
	"errors"
	"path/filepath"
	"unicode/utf8"

	"github.com/jacketzc/Hoptern/internal/archive"
	"github.com/jacketzc/Hoptern/internal/credential"
	"github.com/jacketzc/Hoptern/internal/profile"
)

type exportConsent struct {
	passwords, phrases, keys, jumps bool
	// Saved path -> path returned by the native picker for this export.
	picked map[string]string
}

type exportCounts struct {
	passwords, phrases, keys, missing, failed int
}

func validExportPassword(password, confirm string) bool {
	return password == confirm && utf8.ValidString(password) && utf8.RuneCountInString(password) >= 12
}

func selectedKey(saved, picked string) bool {
	return filepath.IsAbs(picked) && filepath.FromSlash(saved) == filepath.FromSlash(picked)
}

// Only consider saved profiles in the projection. Auto-added hosts have
// separate consent even when they share a private key with a selected host.
func exportSources(d profile.Data, b profile.Backup, ids map[string]bool, jumps []string, allowJumps bool) []profile.Profile {
	included := make(map[string]bool, len(b.Profiles))
	for _, p := range b.Profiles {
		included[p.ID] = ids[p.ID]
	}
	for _, id := range jumps {
		if _, ok := included[id]; ok {
			included[id] = allowJumps
		}
	}
	var sources []profile.Profile
	for _, p := range d.Profiles {
		if included[p.ID] {
			sources = append(sources, p)
		}
	}
	return sources
}

type exportLookup func(context.Context, string, string, string) (string, error)

func gatherExport(ctx context.Context, d profile.Data, b profile.Backup, sources []profile.Profile, opts exportConsent, get exportLookup, readKey func(string) ([]byte, error)) (archive.Payload, exportCounts) {
	out := archive.Payload{Backup: b, Auth: map[string]archive.Secret{}, Keys: map[string][]byte{}}
	var counts exportCounts
	keyIDs := map[string]string{}
	for _, p := range sources {
		if ctx.Err() != nil {
			break
		}
		var secret archive.Secret
		method := p.Method()
		if method == "password" && opts.passwords || method == "key" && opts.phrases {
			switch {
			case p.CredentialRef == "":
				counts.missing++
			case p.Binding != d.Binding(p):
				counts.failed++
			default:
				value, err := get(ctx, p.ID, p.Binding, p.CredentialRef)
				switch {
				case errors.Is(err, credential.ErrNotFound) || err == nil && value == "":
					counts.missing++
				case err != nil:
					counts.failed++
				case method == "password":
					secret.Password = value
					counts.passwords++
				default:
					secret.Passphrase = value
					counts.phrases++
				}
			}
		}
		if method == "key" && opts.keys && ctx.Err() == nil {
			id, seen := keyIDs[p.KeyPath]
			if !seen {
				file := opts.picked[p.KeyPath]
				if !selectedKey(p.KeyPath, file) {
					counts.missing++
				} else if raw, err := readKey(file); err != nil || len(raw) == 0 {
					counts.failed++
				} else {
					id = archive.KeyID(raw)
					out.Keys[id] = raw
				}
				keyIDs[p.KeyPath] = id
			}
			secret.KeyID = id
		}
		if secret != (archive.Secret{}) {
			out.Auth[p.ID] = secret
		}
	}
	counts.keys = len(out.Keys)
	return out, counts
}
