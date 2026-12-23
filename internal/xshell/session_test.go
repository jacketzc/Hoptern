package xshell

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func fixture(t *testing.T, root, name string, raw []byte) string {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	return file
}

func encoded(text string, order binary.ByteOrder) []byte {
	var b bytes.Buffer
	for _, unit := range utf16.Encode([]rune("\ufeff" + text)) {
		_ = binary.Write(&b, order, unit)
	}
	return b.Bytes()
}

const session7 = "[SESSION_INFO]\r\nVersion=7.0\r\n[CONNECTION]\r\nProtocol=SSH\r\nHost=node.invalid\r\n"
const session8 = "[SESSION_INFO]\nVersion=8.0.1\n[Connection]\nProtocol=ssh2\nHost=[2001:db8::1]\n"

func TestSessionInfo(t *testing.T) {
	const base = "[SessionInfo]\nVersion=8.1\n[Connection]\nProtocol=SSH\nHost=node.invalid\n[Connection:KeepAlive]\nKeepAliveInterval=60\nKeepAlive=0\n"
	for _, tc := range []struct{ extra, problem string }{
		{"", ""},
		{"[SESSION_INFO]\nVersion=7.0", "malformed"},
		{"Interval=10", "malformed"},
		{"Enabled=1", "malformed"},
	} {
		var r Record
		r.Profile = profile.Profile{Name: "test", Port: 22}
		if problem := r.parse([]byte(base+tc.extra), nil); problem != tc.problem || r.Profile.Keepalive != 0 {
			t.Fatalf("extra %q: got problem %q, keepalive %d", tc.extra, problem, r.Profile.Keepalive)
		}
	}
}

func TestSessionAuthenticationHints(t *testing.T) {
	const auth = session8 + "[Connection:Authentication]\nUserName=test\n"
	for _, tc := range []struct {
		fields, hint string
		want         AuthEvidence
	}{
		{"Password= \nUserKey=\nPassphrase=", "", AuthEvidence{}},
		{"PASSWORD=opaque==", "password", AuthEvidence{Password: true}},
		{"UserKey=demo.pri", "key", AuthEvidence{UserKey: true, KeyMatches: 1}},
		{"Passphrase=opaque", "", AuthEvidence{Passphrase: true}},
		{"Password=x\nUserKey=demo", "", AuthEvidence{Password: true, UserKey: true, KeyMatches: 1}},
		{"Password=x\nPassphrase=y", "", AuthEvidence{Password: true, Passphrase: true}},
		{"Password=x\nMethod=12", "", AuthEvidence{Password: true}},
		{"UserKey=demo\nMethod=unknown", "", AuthEvidence{UserKey: true, KeyMatches: 1}},
		{"Password=x\nPASSWORD=", "", AuthEvidence{Password: true}},
		{"UserKey=demo\nUserKey=other", "", AuthEvidence{UserKey: true, KeyUnresolved: true}},
		{"UserKey=demo\nUserKey=demo", "", AuthEvidence{UserKey: true, KeyUnresolved: true}},
		{"UserKey=C:\\keys\\demo.pri", "", AuthEvidence{UserKey: true, KeyUnresolved: true}},
		{"[Connection:Proxy]\nPassword=x\nUserKey=demo\nPassphrase=y", "", AuthEvidence{}},
	} {
		var r Record
		r.Profile = profile.Profile{Name: "session", Port: 22}
		problem := r.parse([]byte(auth+tc.fields), map[string]int{"demo.pri": 1})
		if problem != "" || r.Evidence != tc.want || r.Profile.AuthHint != tc.hint || r.Profile.Auth != "pending" || !r.NeedsAuth || r.Profile.CredentialRef != "" || r.Profile.KeyPath != "" {
			t.Errorf("unexpected authentication projection for %q", tc.fields)
		}
	}
}

func TestSelectedFiles(t *testing.T) {
	dir := t.TempDir()
	a := fixture(t, dir, "one/同名.xsh", []byte("\ufeff"+session7+
		"Port=2222\r\nConnectionTimeout=10\r\n[CONNECTION:KEEPALIVE]\r\nInterval=60\r\n"+
		"[CONNECTION:AUTHENTICATION]\r\nUserName=测试\r\nMethod=Password\r\nPassword=ignored\r\n"+
		"Passphrase=ignored\r\nUserKey=ignored\r\nKeyPath=ignored\r\n[LOGIN]\r\nCommand=ignored\r\n"+
		"[TERMINAL]\r\nHost=ignored\r\nUser=ignored\r\n[CONNECTION:PROXY]\r\nProxy=\r\n"))
	b := fixture(t, dir, "two/同名.XSH", encoded(session8+"[CONNECTION:AUTHENTICATION]\nUserName=\nMethod=PublicKey\nUserKey=ignored", binary.BigEndian))
	got, err := Read([]string{a, b})
	if err != nil || len(got) != 2 {
		t.Fatalf("Read: %v, %d rows", err, len(got))
	}
	if got[0].Profile.ID == "" || got[1].Profile.ID == "" || got[0].Profile.ID == got[1].Profile.ID {
		t.Fatal("missing or repeated preview ID")
	}
	want := []Record{
		{Version: "7.0", Evidence: AuthEvidence{Password: true, Passphrase: true, UserKey: true}, Profile: profile.Profile{ID: got[0].Profile.ID, Name: "同名", Host: "node.invalid", Port: 2222, User: "测试", Auth: "password", Timeout: 10, Keepalive: 60}},
		{Version: "8.0.1", KeyLabel: Label("ignored"), Evidence: AuthEvidence{UserKey: true}, NeedsAuth: true, Profile: profile.Profile{ID: got[1].Profile.ID, Name: "同名", Host: "2001:db8::1", Port: 22, Auth: "key"}},
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("unexpected projection for row %d", i)
		}
	}
}

func TestDirectory(t *testing.T) {
	root := t.TempDir()
	fixture(t, root, "中国/上海/连接.xsh", encoded(session8+"Username=运维\nAuth=Agent\nKeepAliveInterval=45\nUseKeepAlive=0", binary.LittleEndian))
	fixture(t, root, "中国/北京/连接.xsh", []byte(session7+"User=test\nAuth=keyboard-interactive\n"))
	fixture(t, root, "中国/other.ini", []byte(session8))
	rows, err := Read([]string{root})
	if err != nil || len(rows) != 2 {
		t.Fatalf("Read: %v, %d rows", err, len(rows))
	}
	for i, row := range rows {
		p := row.Profile
		if row.Problem != "" || row.NeedsAuth || row.HasRouteSettings || p.Name != "连接" || p.Keepalive != 0 ||
			p.Group != []string{"中国/上海", "中国/北京"}[i] || p.Auth != []string{"agent", "interactive"}[i] {
			t.Errorf("unexpected directory row %d", i)
		}
	}
}

func TestPendingChoices(t *testing.T) {
	for _, extra := range []string{
		"ProxyJump=other\nAuth=unknown",
		"JumpHost=other\nAuth=12",
		"ProxyCommand=ignored",
		"[CONNECTION:PROXY]\nType=SOCKS5\nHost=other",
		"[CONNECTION:SSH:JUMP]\nEnabled=1",
		"[CONNECTION:AUTHENTICATION]\nMethod=unknown\n[CONNECTION]\nUseProxy=1",
	} {
		f := fixture(t, t.TempDir(), "example.xsh", []byte(session7+extra))
		rows, err := Read([]string{f})
		if err != nil || len(rows) != 1 {
			t.Fatal("expected a remediable preview")
		}
		r := rows[0]
		if r.Problem != "" || !r.NeedsAuth || !r.HasRouteSettings || r.Profile.Method() == "password" ||
			r.Profile.JumpID != "" || r.Profile.User != "" || r.Profile.ID == "" {
			t.Error("lost remediation requirement or selected a fallback")
		}
	}
}

func TestIndependentRemediation(t *testing.T) {
	root := t.TempDir()
	a := fixture(t, root, "auth.xsh", []byte(session7+"UserName=test\nMethod=0\nUseProxy=0"))
	b := fixture(t, root, "jump.xsh", []byte(session8+"Method=Agent\nJumpHost=0"))
	rows, err := Read([]string{a, b})
	if err != nil || len(rows) != 2 {
		t.Fatal("expected two previews")
	}
	if rows[0].Problem != "" || !rows[0].NeedsAuth || rows[0].HasRouteSettings || rows[0].Profile.Auth != "pending" {
		t.Fatal("unverified numeric method must require explicit authentication")
	}
	if rows[1].Problem != "" || rows[1].NeedsAuth || !rows[1].HasRouteSettings || rows[1].Profile.Auth != "agent" {
		t.Fatal("ambiguous jump name must be flagged in the preview")
	}
}

func TestAmbiguousProxyReferences(t *testing.T) {
	root := t.TempDir()
	for _, value := range []string{"0", "off", "FALSE", "none", "no"} {
		for _, prefix := range []string{session7, session8} {
			for _, section := range []string{"", "[CONNECTION:PROXY]\n"} {
				data := prefix + "User=test\nMethod=Agent\nUseProxy=0\n" + section + "Proxy=" + value
				f := fixture(t, root, "proxy.xsh", []byte(data))
				rows, err := Read([]string{f})
				if err != nil || len(rows) != 1 {
					t.Fatal("expected one remediable record")
				}
				r := rows[0]
				if r.Problem != "" || !r.HasRouteSettings || r.Profile.JumpID != "" || r.NeedsAuth || r.Profile.Auth != "agent" {
					t.Fatalf("Proxy=%s must flag route settings and preserve agent auth", value)
				}
			}
		}
	}
}

func TestBrokenRecordsAreLocal(t *testing.T) {
	for _, tc := range []struct{ text, code string }{
		{"\xff", "encoding"},
		{"\xff\xfe\x00", "encoding"},
		{"\xfe\xff\xd8\x00\x00a", "encoding"},
		{session7 + "\x00", "encoding"},
		{"junk", "malformed"},
		{session8 + "HosT=other", "malformed"},
		{session8 + "Auth=Password\n[CONNECTION:AUTHENTICATION]\nMethod=Agent", "malformed"},
		{strings.Replace(session7, "7.0", "6.0", 1), "version"},
		{strings.Replace(session8, "8.0.1", "8x", 1), "version"},
		{"[CONNECTION]\nProtocol=SSH\nHost=node.invalid", "version"},
		{strings.Replace(session7, "SSH", "TELNET", 1), "protocol"},
		{strings.Replace(session7, "Protocol=SSH", "", 1), "protocol"},
		{strings.Replace(session7, "node.invalid", "", 1), "address"},
		{session7 + "UserName=invalid user", "address"},
		{session7 + "Port=0", "port"},
		{session7 + "Port=65536", "port"},
		{session8 + "Timeout=-1", "timing"},
		{session8 + "KeepAliveInterval=999999999999", "timing"},
	} {
		root := t.TempDir()
		a := fixture(t, root, "bad.xsh", []byte(tc.text))
		b := fixture(t, root, "ok.xsh", []byte(session8))
		rows, err := Read([]string{a, b})
		if err != nil || len(rows) != 2 || rows[0].Problem != tc.code || rows[0].Profile.ID == "" || rows[1].Problem != "" {
			t.Errorf("expected one %s problem and one importable record", tc.code)
		}
	}
}
