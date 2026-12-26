package archive

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"filippo.io/age"
	"github.com/jacketzc/Hoptern/internal/profile"
)

const testPassword = " " + "中文测试备份密码" + "e\u0301" + " "

func TestEncryptedRoundTrip(t *testing.T) {
	p := testPayload(t, testKey(t, true))
	raw, err := Encode(p, testPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(raw, []byte("age-encryption.org/v1\n-> scrypt ")) {
		t.Fatal("expected age passphrase mode")
	}
	for _, marker := range []string{testPassword, testPassphrase, "synthetic password", "one.invalid", "PRIVATE KEY", format} {
		if bytes.Contains(raw, []byte(marker)) {
			t.Fatal("unprotected record")
		}
	}
	got, err := Decode(raw, testPassword)
	if err != nil || !reflect.DeepEqual(got.Auth, p.Auth) || !reflect.DeepEqual(got.Keys, p.Keys) ||
		len(got.Keys) != 1 || got.Backup.Profiles[1].JumpID != "jump" {
		t.Fatal("encrypted backup changed records")
	}
	rejectArchive(t, raw, "")
	rejectArchive(t, raw, strings.TrimSpace(testPassword))
	rejectArchive(t, raw, strings.Replace(testPassword, "e\u0301", "é", 1))
}

func TestArchiveLimits(t *testing.T) {
	p := testPayload(t, testKey(t, false))
	for _, pass := range []string{"", strings.Repeat("界", 11), strings.Repeat("\xff", 12)} {
		if raw, err := Encode(p, pass); err != errArchive || raw != nil {
			t.Fatal("invalid password accepted")
		}
	}
	rejectArchive(t, nil, testPassword)
	rejectArchive(t, make([]byte, Limit+1), testPassword)
	rejectArchive(t, []byte("age-encryption.org/v1\n-> scrypt "+strings.Repeat("x", 1024)+"\n--- "), testPassword)
}

// Small work factors for synthetic input only. Exercise the actual age
// reader, including authentication of the last chunk after complete JSON.
func TestArchiveIntegrity(t *testing.T) {
	p := testPayload(t, testKey(t, false))
	p.Auth = nil
	p.Keys = nil
	plain, err := marshalPayload(p)
	if err != nil {
		t.Fatal(err)
	}
	seal := func(b []byte) []byte {
		t.Helper()
		recipient, err := age.NewScryptRecipient(testPassword)
		if err != nil {
			t.Fatal(err)
		}
		recipient.SetWorkFactor(10)
		var out bytes.Buffer
		w, err := age.Encrypt(&out, recipient)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write(b); err != nil {
			t.Fatal(err)
		}
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
		return out.Bytes()
	}
	local, lock, err := profile.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	prefs := local.Backup(profile.BackupParts{Preferences: true})
	prefs.Preferences.EnterCopy = new(false)
	prefs.Preferences.HistoryMiB = new(500)
	prefs.Preferences.WorkspaceLayout = new("Classic")
	current, err := marshalPayload(Payload{Backup: prefs})
	if err != nil {
		t.Fatal(err)
	}
	legacy := bytes.Replace(current, []byte(`,"EnterCopy":false,"HistoryMiB":500,"WorkspaceLayout":"Classic"`), nil, 1)
	if bytes.Equal(current, legacy) {
		t.Fatal("missing v0.1.2 fields")
	}
	legacy = bytes.Replace(legacy, []byte(`,"DoubleClickUpload":true`), nil, 1)
	for _, wire := range [][]byte{current, legacy} {
		decoded, err := Decode(seal(wire), testPassword)
		if err != nil {
			t.Fatal(err)
		}
		plan, err := decoded.Backup.Plan(local, profile.Skip)
		if err != nil {
			t.Fatal(err)
		}
		want := local.Settings
		if bytes.Equal(wire, current) {
			want.EnterCopy, want.HistoryMiB, want.WorkspaceLayout = false, 500, "Classic"
		} else {
			want.DoubleClickUpload = false
		}
		if !reflect.DeepEqual(plan.Data.Settings, want) {
			t.Fatal("encrypted preferences changed")
		}
	}
	raw := seal(plain)
	got, err := Decode(raw, testPassword)
	if err != nil || len(got.Backup.Profiles) != 3 || len(got.Auth)+len(got.Keys) != 0 {
		t.Fatal("secret-free archive rejected")
	}
	rejectArchive(t, raw[:len(raw)-1], testPassword)
	rejectArchive(t, append(bytes.Clone(raw), 1), testPassword)
	rejectArchive(t, bytes.Replace(raw, []byte(" 10\n"), []byte(" 30\n"), 1), testPassword)
	rejectArchive(t, seal(bytes.Replace(plain, []byte(format), []byte("other"), 1)), testPassword)
	rejectArchive(t, seal(bytes.Replace(plain, []byte("\"Version\":1"), []byte("\"Version\":2"), 1)), testPassword)
	p.Backup.Profiles[0].Name = strings.Repeat("x", 1<<16)
	plain, err = marshalPayload(p)
	if err != nil {
		t.Fatal(err)
	}
	multi := seal(plain)
	if _, err := Decode(multi, testPassword); err != nil {
		t.Fatal(err)
	}
	multi[len(multi)-1] ^= 1
	rejectArchive(t, multi, testPassword)
}

func rejectArchive(t *testing.T, raw []byte, password string) {
	t.Helper()
	got, err := Decode(raw, password)
	if err != errArchive || !reflect.DeepEqual(got, Payload{}) {
		t.Fatal("invalid archive returned data or an underlying error")
	}
}
