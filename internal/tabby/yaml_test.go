package tabby

import (
	"bytes"
	"slices"
	"testing"
)

func TestTabbyYAML(t *testing.T) {
	const config = `version: 7
groups:
  - {id: child, name: '甲 #1', parent: root}
  - {id: root, name: Lab}
profiles:
  - type: ssh
    group: child
    name: "一: 二"
    options:
      host: 127.0.0.1
      user: 007
      auth: publicKey
      privateKeys: ['C:\synthetic\one', '/synthetic/two']
      password: never-include
      passphrase: never-include
      loginScripts:
        - command: |
            never-include
      forwardedPorts: [{host: never-include}]
  - type: ssh
    options: {host: '::1', port: '2222', auth: keyboardInteractive, proxyCommand: never-include}
  - type: ssh
    options: {host: 127.0.0.1, auth: agent, jumpHost: null, useProxy: false}
  - type: ssh
    options: {host: 127.0.0.1, auth: password, jumpHost: abc}
  - type: local
  - type: ssh
    options: {host: 127.0.0.1, port: 0}
vault: never-include
`
	want := []Record{
		{Name: "一: 二", Group: "Lab/甲 #1", Host: "127.0.0.1", User: "007", Auth: "key", Port: 22, KeyCount: 2},
		{Name: "::1", Host: "::1", Auth: "interactive", Port: 2222, ReviewRoute: true},
		{Name: "127.0.0.1", Host: "127.0.0.1", Auth: "agent", Port: 22},
		{Name: "127.0.0.1", Host: "127.0.0.1", Auth: "password", Port: 22, ReviewRoute: true},
		{Problem: "protocol"}, {Problem: "port"},
	}
	for _, raw := range [][]byte{[]byte(config), bytes.ReplaceAll([]byte("\ufeff"+config), []byte("\n"), []byte("\r\n"))} {
		got, err := Parse(raw)
		if err != nil || !slices.Equal(got, want) {
			t.Fatal("Tabby YAML field projection changed", err)
		}
	}
}

func TestTabbyNativeGroups(t *testing.T) {
	const config = `groups:
  - {id: dev-a, name: Dev, parentGroupId: a}
  - {id: dev-b, name: Dev, parentGroupId: b}
  - {id: sub, name: Sub, parentGroupId: dev-a}
  - {id: a, name: Alpha, parentGroupId: null, defaults: {ssh: {options: {jumpHost: synthetic-jump}}}}
  - {id: b, name: Beta, parentGroupId: ""}
profiles:
  - {type: ssh, name: api, group: dev-a, options: {host: a.example.invalid}}
  - {type: ssh, name: api, group: dev-b, options: {host: b.example.invalid}}
  - {type: ssh, name: api, group: sub, options: {host: sub.example.invalid}}
`
	rows, err := Parse([]byte(config))
	if err != nil || len(rows) != 3 {
		t.Fatal("expected three SSH rows", err)
	}
	for i, want := range []struct {
		path   string
		review bool
	}{{"Alpha/Dev", true}, {"Beta/Dev", false}, {"Alpha/Dev/Sub", true}} {
		if r := rows[i]; r.Group != want.path || r.ReviewRoute != want.review || r.Problem != "" {
			t.Errorf("row %d: group %q, review %t, problem %q", i, r.Group, r.ReviewRoute, r.Problem)
		}
	}
}

func TestTabbyYAMLRejectsWholeInput(t *testing.T) {
	const prefix = "profiles:\n  - type: ssh\n    options: {host: 127.0.0.1}\n"
	for _, tc := range []struct {
		input string
		want  error
	}{
		{"", ErrEmpty}, {"# comment\n", ErrEmpty}, {"---\n", ErrEmpty},
		{"encrypted: true\ndata: opaque", ErrEncrypted},
		{prefix + "encryptedPart: opaque", ErrEncrypted}, {"vault: opaque", ErrEncrypted},
		{prefix + "  - [", ErrInvalid}, {prefix + "profiles: []", ErrInvalid},
		{prefix + "---\nprofiles: []", ErrInvalid}, {prefix + "a: *missing", ErrInvalid},
		{prefix + "a: &x {host: ignored}\nb: *x", ErrInvalid},
		{prefix + "a: {<<: {jumpHost: hidden}}", ErrInvalid},
		{prefix + "\xff", ErrInvalid}, {"settings: {}", ErrInvalid},
		{string(make([]byte, Limit+1)), ErrInvalid},
	} {
		rows, err := Parse([]byte(tc.input))
		if rows != nil || err != tc.want {
			t.Fatalf("expected %v with no surviving sessions, got %v", tc.want, err)
		}
	}
}
