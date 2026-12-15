package netprobe

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

const (
	source  = "source"
	partial = "task1.part"
	final   = "final"
)

// The SSH peer only gets these operations on the fixture files.
type disk struct{ *os.Root }

func (d disk) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	switch r.Filepath {
	case "/" + source:
		return d.Open(source)
	case "/" + partial:
		return d.Open(partial)
	case "/" + final:
		return d.Open(final)
	}
	return nil, os.ErrPermission
}
func (d disk) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if r.Filepath != "/"+partial {
		return nil, os.ErrPermission
	}
	return d.OpenFile(partial, os.O_WRONLY, 0)
}
func (d disk) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	if r.Method != "Stat" {
		return nil, os.ErrPermission
	}
	switch r.Filepath {
	case "/" + source, "/" + partial, "/" + final:
		fi, err := d.Lstat(r.Filepath[1:])
		if err != nil {
			return nil, err
		}
		return entry{fi}, nil
	}
	return nil, os.ErrPermission
}

type entry struct{ os.FileInfo }

func (e entry) ListAt(out []os.FileInfo, offset int64) (int, error) {
	if offset != 0 || len(out) == 0 {
		return 0, io.EOF
	}
	out[0] = e.FileInfo
	return 1, io.EOF
}

// This particular fixture can publish a new name without replacing a
// competing file. No claim about arbitrary SFTP servers or crash durability.
func (d disk) publish() error {
	if err := d.Link(partial, final); err != nil {
		return err
	}
	return d.Remove(partial)
}
func (d disk) Filecmd(r *sftp.Request) error {
	if r.Method == "Rename" && r.Filepath == "/"+partial && r.Target == "/"+final {
		return d.publish()
	}
	return os.ErrPermission
}

func (x *link) accept(t *testing.T, kind string) (ssh.Channel, <-chan *ssh.Request) {
	n := receive(t, x.channels)
	if n.ChannelType() != kind {
		t.Fatal("unexpected channel")
	}
	ch, r, err := n.Accept()
	check(t, err)
	return ch, r
}

func files(t *testing.T, x *link, d disk) *sftp.Client {
	type result struct {
		client *sftp.Client
		err    error
	}
	created := make(chan result, 1)
	go func() {
		c, err := sftp.NewClient(x.client)
		created <- result{c, err}
	}()
	ch, reqs := x.accept(t, "session")
	r := receive(t, reqs)
	if r.Type != "subsystem" || !bytes.Equal(r.Payload, ssh.Marshal(struct{ Name string }{"sftp"})) {
		t.Fatal("only the SFTP subsystem is allowed")
	}
	check(t, r.Reply(true, nil))
	srv := sftp.NewRequestServer(ch, sftp.Handlers{FileGet: d, FilePut: d, FileCmd: d, FileList: d})
	done := make(chan struct{})
	go func() { defer close(done); defer srv.Close(); srv.Serve() }()
	t.Cleanup(func() {
		x.client.Close()
		select {
		case <-done:
		case <-time.After(limit):
			t.Error("SFTP handler did not exit")
		}
	})
	res := receive(t, created)
	check(t, res.err)
	t.Cleanup(func() { res.client.Close() })
	return res.client
}

func interactive(t *testing.T, x *link) func() {
	type result struct {
		ch  ssh.Channel
		err error
	}
	done := make(chan result, 1)
	go func() {
		ch, _, err := x.client.OpenChannel("probe", nil)
		done <- result{ch, err}
	}()
	b, _ := x.accept(t, "probe")
	t.Cleanup(func() { b.Close() })
	a := receive(t, done)
	check(t, a.err)
	t.Cleanup(func() { a.ch.Close() })
	return func() {
		exchange(t, a.ch, b)
		exchange(t, b, a.ch)
	}
}

func exchange(t *testing.T, src io.Writer, dst io.Reader) {
	t.Helper()
	const marker = "T0"
	_, err := io.WriteString(src, marker)
	check(t, err)
	var got [len(marker)]byte
	_, err = io.ReadFull(dst, got[:])
	check(t, err)
	if string(got[:]) != marker {
		t.Fatal("marker mismatch")
	}
}

func TestV17IndependentAuth(t *testing.T) {
	k := newKeys(t)
	l := listen(t)
	c, s := k.configs()
	ui, err := handshake(t, l, c, s)
	check(t, err)
	ping := interactive(t, ui)
	ping()
	c, s = k.configs()
	c.Auth = []ssh.AuthMethod{ssh.PublicKeys(k.agentSigner(t))}
	refuse := *s
	refuse.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, denied }
	if _, err = handshake(t, l, c, &refuse); err == nil || !strings.Contains(err.Error(), "unable to authenticate") {
		t.Fatalf("expected independent rejection: %v", err)
	}
	ping()
	file, err := handshake(t, l, c, s)
	check(t, err)
	if bytes.Equal(ui.client.SessionID(), file.client.SessionID()) {
		t.Fatal("shared session")
	}
	f := files(t, file, tempDisk(t))
	check(t, f.Close())
	ping()
	file.client.Close()
	ping()
	t.Log("distinct sessions; same interactive channel after file auth refusal, SFTP close and file transport close")
}

func tempDisk(t *testing.T) disk {
	root, err := os.OpenRoot(t.TempDir())
	check(t, err)
	t.Cleanup(func() { root.Close() })
	return disk{root}
}
