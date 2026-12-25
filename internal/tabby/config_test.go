package tabby

import (
	"slices"
	"testing"
)

func TestTabbyProjection(t *testing.T) {
	groups := []any{
		object{"id": "team", "name": "研发", "parent": "org"},
		object{"id": "org", "name": "Parent"},
		object{"id": "edge", "name": "Via", "defaults": object{"ssh": object{"options": object{"jumpHost": "foreign"}}}},
	}
	for _, tc := range []struct{ method, want string }{
		{"password", "password"}, {"publicKey", "key"}, {"agent", "agent"},
		{"keyboardInteractive", "interactive"}, {"keyboard-interactive", "interactive"}, {"auto", ""}, {"", ""},
	} {
		opts := object{"host": "127.0.0.1", "user": "007", "auth": tc.method, "privateKeys": []any{"one", "two"},
			"passphrase": "discard", "scripts": []any{"discard"}, "jumpHost": nil, "proxyCommand": ""}
		m := object{"name": "测试", "type": "ssh", "group": "team", "options": opts}
		root := object{"profiles": []any{m}, "groups": groups}
		rows, err := project(root)
		want := Record{Name: "测试", Group: "Parent/研发", Host: "127.0.0.1", Port: 22, User: "007", Auth: tc.want, KeyCount: 2}
		if err != nil || !slices.Equal(rows, []Record{want}) {
			t.Fatalf("projection failed for %q", tc.method)
		}
		m["group"] = "edge"
		opts["port"], opts["user"] = "2222", nil
		rows, err = project(root)
		if err != nil || !rows[0].ReviewRoute || rows[0].Port != 2222 || rows[0].User != "" {
			t.Fatal("lost inherited route, port or missing user")
		}
	}
}

func TestTabbyRouteReview(t *testing.T) {
	for _, key := range []string{"jumpHost", "proxyCommand", "httpProxy", "socksProxy", "proxyJump", "proxy", "bastionHost"} {
		for _, value := range []any{"0", "off", object{"host": "127.0.0.1"}, true} {
			opts := object{"host": "::1", key: value}
			m := object{"type": "ssh", "options": opts}
			if !session(m, nil, false).ReviewRoute {
				t.Fatalf("missed route %s", key)
			}
			delete(opts, key)
			root := object{"profiles": []any{m}, "profileDefaults": object{"ssh": object{"options": object{key: value}}}}
			rows, err := project(root)
			if err != nil || !rows[0].ReviewRoute {
				t.Fatalf("missed inherited route %s", key)
			}
		}
	}
}

func TestTabbyRejections(t *testing.T) {
	for _, root := range []object{{}, {"profiles": "wrong"}, {"profiles": make([]any, maxRows+1)}, {"profiles": []any{}, "groups": "wrong"}} {
		if _, err := project(root); err != ErrInvalid {
			t.Fatal("accepted unsupported config")
		}
	}
	for _, root := range []object{{"encrypted": true, "profiles": []any{}}, {"encryptedPart": "opaque"}, {"vault": "opaque"}} {
		if _, err := project(root); err != ErrEncrypted {
			t.Fatal("encrypted input not recognized")
		}
	}
	groupList := []any{
		object{"id": "cycle", "name": "bad", "parent": "cycle"},
		object{"id": "dup", "name": "one"}, object{"id": "dup", "name": "two"},
		object{"id": "slash", "name": "a/b"},
	}
	valid := object{"host": "127.0.0.1"}
	for _, tc := range []struct {
		row    object
		reason string
	}{
		{object{"type": "local"}, "protocol"}, {nil, "malformed"},
		{object{"type": "ssh"}, "address"},
		{object{"type": "ssh", "options": object{"host": "127.0.0.1\n"}}, "address"},
		{object{"type": "ssh", "options": valid, "group": []any{"unknown"}}, "group"},
		{object{"type": "ssh", "options": object{"host": "::1", "port": "65536"}}, "port"},
		{object{"type": "ssh", "options": valid, "group": "cycle"}, "group"},
		{object{"type": "ssh", "options": valid, "group": "absent"}, "group"},
		{object{"type": "ssh", "options": valid, "group": "dup"}, "group"},
		{object{"type": "ssh", "options": valid, "group": "slash"}, "group"},
	} {
		rows, err := project(object{"groups": groupList, "profiles": []any{tc.row, object{"type": "ssh", "options": valid}}})
		if err != nil || len(rows) != 2 || rows[0] != (Record{Problem: tc.reason}) || rows[1].Problem != "" {
			t.Fatalf("incorrect disposition for %s", tc.reason)
		}
	}
}
