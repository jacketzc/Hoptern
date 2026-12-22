package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/jacketzc/Hoptern/internal/profile"
)

func exportKeyFixtures(dir string, n int) (profile.Data, exportConsent) {
	var d profile.Data
	opts := exportConsent{keys: true, picked: map[string]string{}}
	for i := range n {
		id := strconv.Itoa(i)
		path := filepath.Join(dir, id)
		d.Profiles = append(d.Profiles, profile.Profile{ID: id, KeyPath: path})
		opts.picked[path] = path
	}
	return d, opts
}

func TestBackupExportKeyLimits(t *testing.T) {
	for _, tc := range []struct {
		name        string
		count, size int
	}{
		{"count", 256, 8},
		{"total bytes", 8, 1 << 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, opts := exportKeyFixtures(t.TempDir(), tc.count+2)
			var buffers [][]byte
			read := func(string) ([]byte, error) {
				b := make([]byte, tc.size)
				binary.LittleEndian.PutUint64(b, uint64(len(buffers)+1))
				buffers = append(buffers, b)
				return b, nil
			}
			backup := d.Backup(profile.BackupParts{Profiles: true})
			out, _, err := gatherExport(t.Context(), d, backup, d.Profiles, opts, nil, read)
			if err != errExportLimit || len(buffers) != tc.count+1 || len(out.Auth)+len(out.Keys) != 0 {
				t.Fatalf("limit did not stop collection, reads %d", len(buffers))
			}
			zero := make([]byte, tc.size)
			for _, raw := range buffers {
				if !bytes.Equal(raw, zero) {
					t.Fatal("overflow left a private key buffer")
				}
			}
		})
	}
}

func TestBackupExportDuplicateBuffers(t *testing.T) {
	d, opts := exportKeyFixtures(t.TempDir(), 3)
	var first, duplicate []byte
	read := func(path string) ([]byte, error) {
		switch path {
		case d.Profiles[0].KeyPath:
			first = []byte("synthetic")
			return first, nil
		case d.Profiles[1].KeyPath:
			duplicate = bytes.Clone(first)
			return duplicate, nil
		default:
			if !bytes.Equal(duplicate, make([]byte, len(first))) || string(first) != "synthetic" {
				t.Fatal("duplicate was not cleared before the next read")
			}
			return nil, profile.Invalid
		}
	}
	out, c, err := gatherExport(t.Context(), d, d.Backup(profile.BackupParts{Profiles: true}), d.Profiles, opts, nil, read)
	if err != nil || c.keys != 1 || c.failed != 1 || len(out.Auth) != 2 || out.Auth["0"].KeyID != out.Auth["1"].KeyID {
		t.Fatal("duplicate key association")
	}
	clearExportSecrets(out)
	if !bytes.Equal(first, make([]byte, len(first))) {
		t.Fatal("lost original buffer")
	}
}

func TestBackupExportCredentialLimits(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		profiles, bytes, reads int
	}{
		{"entries", 4097, 1, 0},
		{"single secret", 2, (16 << 10) + 1, 1},
		{"total bytes", 514, 16 << 10, 513},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var d profile.Data
			for i := range tc.profiles {
				p := profile.Profile{ID: strconv.Itoa(i), CredentialRef: "fixture"}
				p.Binding = d.Binding(p)
				d.Profiles = append(d.Profiles, p)
			}
			reads := 0
			secret := strings.Repeat("x", tc.bytes)
			get := func(context.Context, string, string, string) (string, error) { reads++; return secret, nil }
			out, _, err := gatherExport(t.Context(), d, d.Backup(profile.BackupParts{Profiles: true}), d.Profiles, exportConsent{passwords: true}, get, nil)
			if err != errExportLimit || reads != tc.reads || len(out.Auth) != 0 {
				t.Fatalf("credential limit, reads %d", reads)
			}
		})
	}
}
