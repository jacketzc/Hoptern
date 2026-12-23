package archive

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func testPayload(t *testing.T, key []byte) Payload {
	t.Helper()
	// This path deliberately doesn't exist. The codec must use only the
	// supplied bytes, even for legacy profiles using implicit auth methods.
	path := filepath.Join(t.TempDir(), "unavailable")
	d := profile.Data{Profiles: []profile.Profile{
		{ID: "jump", Host: "jump.invalid", Port: 22, User: "user", CredentialRef: "vault-marker"},
		{ID: "one", Host: "one.invalid", Port: 22, User: "user", JumpID: "jump", KeyPath: path},
		{ID: "two", Host: "two.invalid", Port: 22, User: "user", Auth: "key", KeyPath: path},
	}}
	id := KeyID(key)
	return Payload{
		Backup: d.Backup(profile.BackupParts{Profiles: true}),
		Auth: map[string]Secret{
			"jump": {Password: "synthetic password"},
			"one":  {KeyID: id, Passphrase: testPassphrase},
			"two":  {KeyID: id},
		},
		Keys: map[string][]byte{id: key},
	}
}

func TestPayloadSelections(t *testing.T) {
	p := testPayload(t, testKey(t, true))
	for _, selection := range []Payload{
		p,
		{Backup: p.Backup},
		{Backup: p.Backup, Auth: map[string]Secret{"one": {Passphrase: testPassphrase}}},
		{Backup: profile.Backup{Version: 1, Groups: []profile.Group{{Path: "empty"}}}},
	} {
		raw, err := marshalPayload(selection)
		if err != nil || bytes.Contains(raw, []byte("vault-marker")) {
			t.Fatal("invalid credential projection")
		}
		got, err := unmarshalPayload(raw)
		if err != nil || !reflect.DeepEqual(got.Auth, selection.Auth) || !reflect.DeepEqual(got.Keys, selection.Keys) ||
			!reflect.DeepEqual(got.Backup.Profiles, selection.Backup.Profiles) || !reflect.DeepEqual(got.Backup.Groups, selection.Backup.Groups) {
			t.Fatal("lost selection or changed profile references")
		}
	}
}

func TestRejectPayload(t *testing.T) {
	key := testKey(t, false)
	for name, change := range map[string]func(*Payload){
		"missing profile": func(p *Payload) {
			delete(p.Auth, "jump")
			p.Auth["missing"] = Secret{Password: "synthetic"}
		},
		"virtual": func(p *Payload) {
			p.Backup.Profiles[0].ID = "sshconfig:jump"
			p.Auth = nil
			p.Keys = nil
			p.Backup.Profiles[1].JumpID = ""
		},
		"invalid backup": func(p *Payload) { p.Backup.Profiles[1].JumpID = "missing" },
		"inner version":  func(p *Payload) { p.Backup.Version++ },
		"key mismatch":   func(p *Payload) { p.Keys[KeyID(key)] = testKey(t, false) },
		"missing key":    func(p *Payload) { p.Keys = nil },
		"orphan":         func(p *Payload) { p.Auth = nil },
		"malformed key":  func(p *Payload) { *p = testPayload(t, []byte("bad")) },
		"large key":      func(p *Payload) { *p = testPayload(t, make([]byte, keyLimit+1)) },
		"wrong method":   func(p *Payload) { p.Auth["two"] = Secret{Password: "synthetic"} },
		"agent":          func(p *Payload) { p.Backup.Profiles[0].Auth = "agent" },
		"interactive":    func(p *Payload) { p.Backup.Profiles[0].Auth = "interactive" },
		"empty":          func(p *Payload) { p.Auth["jump"] = Secret{} },
		"invalid utf8":   func(p *Payload) { p.Auth["jump"] = Secret{Password: "\xff"} },
		"large secret":   func(p *Payload) { p.Auth["jump"] = Secret{Password: strings.Repeat("x", secretLimit+1)} },
		"many entries":   func(p *Payload) { p.Backup.Groups = make([]profile.Group, entryLimit+1) },
	} {
		t.Run(name, func(t *testing.T) {
			p := testPayload(t, key)
			change(&p)
			if b, err := marshalPayload(p); err != errArchive || b != nil {
				t.Fatal("invalid export accepted")
			}
			if name == "invalid utf8" { // Marshal would replace it.
				return
			}
			raw, err := json.Marshal(envelope{format, version, p})
			if err != nil {
				t.Fatal(err)
			}
			rejectPayload(t, raw)
		})
	}
}

func TestWireFormat(t *testing.T) {
	raw, err := marshalPayload(testPayload(t, testKey(t, false)))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		bytes.Replace(raw, []byte(format), []byte("other"), 1),
		bytes.Replace(raw, []byte("\"Version\":1"), []byte("\"Version\":2"), 1),
		bytes.Replace(raw, []byte("\"Version\":1"), []byte("\"Version\":2,\"Version\":1"), 1),
		append([]byte("{\"Unknown\":0,"), raw[1:]...),
		append(bytes.Clone(raw), '0'),
		make([]byte, plainLimit+1),
	} {
		rejectPayload(t, bad)
	}
}

func TestCollectionPreflight(t *testing.T) {
	// Test the check that runs before json.Unmarshal. A rejection during
	// canonical re-encoding would already have allocated the merged maps.
	check := func(raw string) bool {
		return boundedJSON(json.NewDecoder(strings.NewReader(raw)), reflect.TypeFor[envelope]())
	}
	entries := make([]string, entryLimit)
	for i := range entries {
		entries[i] = `"` + strconv.Itoa(i) + `":{}`
	}
	auth := `"Auth":{` + strings.Join(entries, ",") + `}`
	if !check("{"+auth+"}") || !check(`{"Auth":{"A":{},"a":{}}}`) {
		t.Fatal("preflight rejected bounded, case-sensitive IDs")
	}
	keys := strings.ReplaceAll(strings.Join(entries[:keyCountLimit+1], ","), "{}", `""`)
	for name, raw := range map[string]string{
		"merged maps":         `{` + auth + `,"Auth":{"extra":{}}}`,
		"case alias":          `{` + auth + `,"aUtH":{"extra":{}}}`,
		"escaped field":       `{"Auth":{},"\u0041uth":{}}`,
		"single alias":        `{"auth":{}}`,
		"nested alias":        `{"Backup":{"Preferences":{"Keys":{},"\u212Aeys":{}}}}`,
		"repeated parent":     `{"Backup":{"References":{}},"Backup":{"References":{}}}`,
		"repeated map key":    `{"Auth":{"one":{},"one":{}}}`,
		"secret alias":        `{"Auth":{"one":{"Password":"a","password":"b"}}}`,
		"oversized key table": `{"Keys":{` + keys + `}}`,
	} {
		t.Run(name, func(t *testing.T) {
			if check(raw) {
				t.Fatal("ambiguous or oversized collection reached typed decoding")
			}
		})
	}
}

func rejectPayload(t *testing.T, raw []byte) {
	t.Helper()
	if p, err := unmarshalPayload(raw); err != errArchive || !reflect.DeepEqual(p, Payload{}) {
		t.Fatal("invalid import returned data or leaked an error")
	}
}
