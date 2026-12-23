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

// Mirror the private version 1 limits in internal/archive/payload.go. Encode
// validates again, but waiting until then would retain an unbounded collection.
const (
	exportEntryLimit    = 4096
	exportSecretLimit   = 16 << 10
	exportSecretsLimit  = 8 << 20
	exportKeyCountLimit = 256
	exportKeysLimit     = 8 << 20
)

var errExportLimit = errors.New("export exceeds archive limits")

func clearExportSecrets(p archive.Payload) {
	for _, raw := range p.Keys {
		clear(raw)
	}
	clear(p.Keys)
	clear(p.Auth)
}

func gatherExport(ctx context.Context, d profile.Data, b profile.Backup, sources []profile.Profile, opts exportConsent, get exportLookup, readKey func(string) ([]byte, error)) (archive.Payload, exportCounts, error) {
	if max(len(sources), len(b.Profiles), len(b.Groups), len(b.Mappings), len(b.Favorites), len(b.References)) > exportEntryLimit ||
		b.Preferences != nil && max(len(b.Preferences.Keys), len(b.Preferences.LocalArgs)) > exportEntryLimit {
		return archive.Payload{}, exportCounts{}, errExportLimit
	}
	out := archive.Payload{Backup: b, Auth: map[string]archive.Secret{}, Keys: map[string][]byte{}}
	abort := func(err error) (archive.Payload, exportCounts, error) {
		clearExportSecrets(out)
		return archive.Payload{}, exportCounts{}, err
	}
	var counts exportCounts
	var keyBytes, secretBytes int
	keyIDs := map[string]string{}
	for _, p := range sources {
		if err := ctx.Err(); err != nil {
			return abort(err)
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
				case len(value) > exportSecretLimit || len(value) > exportSecretsLimit-secretBytes:
					return abort(errExportLimit)
				case method == "password":
					secret.Password = value
					counts.passwords++
				default:
					secret.Passphrase = value
					counts.phrases++
				}
				secretBytes += len(secret.Password) + len(secret.Passphrase)
			}
		}
		if method == "key" && opts.keys && ctx.Err() == nil {
			id, seen := keyIDs[p.KeyPath]
			if !seen {
				file := opts.picked[p.KeyPath]
				if !selectedKey(p.KeyPath, file) {
					counts.missing++
				} else if raw, err := readKey(file); err != nil || len(raw) == 0 {
					clear(raw)
					counts.failed++
				} else {
					id = archive.KeyID(raw)
					switch {
					case out.Keys[id] != nil:
						clear(raw)
					case len(out.Keys) >= exportKeyCountLimit || len(raw) > exportKeysLimit-keyBytes:
						clear(raw)
						return abort(errExportLimit)
					default:
						out.Keys[id] = raw
						keyBytes += len(raw)
					}
				}
				keyIDs[p.KeyPath] = id
			}
			secret.KeyID = id
		}
		if secret != (archive.Secret{}) {
			out.Auth[p.ID] = secret
		}
	}
	if err := ctx.Err(); err != nil {
		return abort(err)
	}
	counts.keys = len(out.Keys)
	return out, counts, nil
}
