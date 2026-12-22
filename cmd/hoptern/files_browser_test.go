package main

import (
	"context"
	"net"
	"os"
	"path"
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/jacketzc/Hoptern/internal/sftptest"
	"github.com/pkg/sftp"
)

func browserSFTP(t *testing.T, dir string) *sftp.Client {
	t.Helper()
	left, right := net.Pipe()
	server, err := sftptest.New(left, dir)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	t.Cleanup(func() { right.Close(); server.Close() })
	client, err := sftp.NewClientPipe(right, right)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

func TestFilesListing(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(path.Join(dir, "folder"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path.Join(dir, "data"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("folder", path.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*sftp.Client{nil, browserSFTP(t, dir)} {
		dir := dir
		if c != nil {
			dir = sftptest.Path(dir)
		}
		got, rows, err := listFiles(t.Context(), c, dir)
		rows, _ = fileRows(rows, ui.SortOrder{}, "", true)
		if err != nil || got != dir || len(rows) != 3 || rows[0].Name() != "folder" || rows[1].Size() != 5 || rows[2].Mode()&os.ModeSymlink == 0 {
			t.Fatalf("unexpected listing %v %v", rows, err)
		}
		if _, _, err = listFiles(t.Context(), c, path.Join(dir, "missing")); err == nil {
			t.Fatal("missing directory accepted")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, _, err = listFiles(ctx, c, dir); err == nil {
			t.Fatal("canceled listing accepted")
		}
	}
}
