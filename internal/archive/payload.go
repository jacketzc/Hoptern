package archive

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/sshconfig"
)

const (
	format        = "Hoptern-Backup"
	version       = 1
	plainLimit    = 32 << 20
	backupLimit   = 16 << 20
	entryLimit    = 4096
	secretLimit   = 16 << 10
	secretsLimit  = 8 << 20
	keyCountLimit = 256
	keysLimit     = 8 << 20
)

var errArchive = errors.New("invalid encrypted backup or password")

// Auth is indexed by source profile ID. Keys is indexed by KeyID, so
// several profiles can share one key without sharing a credential.
type Payload struct {
	Backup profile.Backup
	Auth   map[string]Secret
	Keys   map[string][]byte
}

type Secret struct {
	Password, Passphrase, KeyID string
}

type envelope struct {
	Format  string
	Version int
	Payload
}

func marshalPayload(p Payload) ([]byte, error) {
	if !validEntries(p.Backup) || !validSecrets(p) {
		return nil, errArchive
	}
	b, err := json.Marshal(p.Backup)
	if err != nil || len(b) > backupLimit {
		return nil, errArchive
	}
	if _, err := profile.DecodeBackup(b); err != nil {
		return nil, errArchive
	}
	raw, err := json.Marshal(envelope{format, version, p})
	if err != nil || len(raw) > plainLimit {
		clear(raw)
		return nil, errArchive
	}
	return raw, nil
}

func unmarshalPayload(raw []byte) (Payload, error) {
	// Limit collection sizes before allocating typed slices or maps. A
	// small array of empty objects can expand into many large profiles.
	if len(raw) > plainLimit || !boundedJSON(json.NewDecoder(bytes.NewReader(raw)), reflect.TypeFor[envelope]()) {
		return Payload{}, errArchive
	}
	var e envelope
	if json.Unmarshal(raw, &e) != nil || e.Format != format || e.Version != version {
		return Payload{}, errArchive
	}
	// Version 1 uses the exact compact encoding emitted above. Reject
	// noncanonical values and lossy string decoding.
	canonical, err := marshalPayload(e.Payload)
	defer clear(canonical)
	if err != nil || !bytes.Equal(raw, canonical) {
		return Payload{}, errArchive
	}
	return e.Payload, nil
}

// Follow the nonrecursive v1 schema. Each collection has a single field
// path, so rejecting repeated fields at every level makes its entry limit
// cumulative even for maps that encoding/json would otherwise merge.
func boundedJSON(d *json.Decoder, typ reflect.Type) bool {
	t, err := d.Token()
	if err != nil {
		return false
	}
	if typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch t {
	case json.Delim('{'):
		limit := entryLimit
		if typ == reflect.TypeFor[map[string][]byte]() {
			limit = keyCountLimit
		}
		seen := make(map[string]bool)
		for d.More() {
			token, err := d.Token()
			name, ok := token.(string)
			if err != nil || !ok || len(seen) >= limit || seen[name] {
				return false
			}
			seen[name] = true
			var child reflect.Type
			switch typ.Kind() {
			case reflect.Struct:
				// v1 uses exported Go names verbatim. Only map keys
				// (such as profile IDs) may differ solely by case.
				field, ok := typ.FieldByName(name)
				if !ok || !field.IsExported() || field.Anonymous {
					return false
				}
				child = field.Type
			case reflect.Map:
				child = typ.Elem()
			default:
				return false
			}
			if !boundedJSON(d, child) {
				return false
			}
		}
	case json.Delim('['):
		if (typ.Kind() != reflect.Array && typ.Kind() != reflect.Slice) || typ.Elem().Kind() == reflect.Uint8 {
			return false
		}
		limit := entryLimit
		if typ.Kind() == reflect.Array {
			limit = typ.Len()
		}
		for n := 0; d.More(); n++ {
			if n >= limit || !boundedJSON(d, typ.Elem()) {
				return false
			}
		}
	default:
		return true
	}
	_, err = d.Token()
	return err == nil
}

func validEntries(b profile.Backup) bool {
	if max(len(b.Profiles), len(b.References), len(b.Groups), len(b.Favorites), len(b.Mappings)) > entryLimit {
		return false
	}
	if s := b.Preferences; s != nil && max(len(s.Keys), len(s.LocalArgs)) > entryLimit {
		return false
	}
	// Profile validation materializes implicit parent groups.
	groups := make(map[string]bool)
	for _, g := range b.Groups {
		groups[g.Path] = true
	}
	for _, v := range b.Profiles {
		if !utf8.ValidString(v.ID) || strings.HasPrefix(v.ID, sshconfig.IDPrefix) ||
			len(v.Group) > 4096 || strings.Count(v.Group, "/") > 255 {
			return false
		}
		for group := v.Group; group != ""; {
			groups[group] = true
			if len(groups) > entryLimit {
				return false
			}
			i := strings.LastIndexByte(group, '/')
			if i < 0 {
				break
			}
			group = group[:i]
		}
	}
	return true
}

func validSecrets(p Payload) bool {
	if len(p.Auth) > len(p.Backup.Profiles) || len(p.Keys) > keyCountLimit {
		return false
	}
	used := make(map[string]bool)
	matched, secretBytes := 0, 0
	for _, v := range p.Backup.Profiles {
		s, ok := p.Auth[v.ID]
		if !ok {
			continue
		}
		matched++
		secretBytes += len(s.Password) + len(s.Passphrase)
		if s == (Secret{}) || secretBytes > secretsLimit || max(len(s.Password), len(s.Passphrase)) > secretLimit ||
			!utf8.ValidString(s.Password) || !utf8.ValidString(s.Passphrase) {
			return false
		}
		switch (profile.Profile{Auth: v.Auth, KeyPath: v.KeyPath}).Method() {
		case "password":
			if s.Passphrase != "" || s.KeyID != "" {
				return false
			}
		case "key":
			if s.Password != "" {
				return false
			}
			if s.KeyID != "" {
				if _, ok := p.Keys[s.KeyID]; !ok {
					return false
				}
				used[s.KeyID] = true
			}
		default:
			return false
		}
	}
	if matched != len(p.Auth) || len(used) != len(p.Keys) {
		return false
	}
	total := 0
	for id, raw := range p.Keys {
		total += len(raw)
		if total > keysLimit || len(raw) > keyLimit || id != KeyID(raw) || !validKey(raw) {
			return false
		}
	}
	return true
}
