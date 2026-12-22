//go:build ignore

// Generate synthetic, offline upgrade fixtures only inside fresh user roots.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jacketzc/Hoptern/internal/profile"
	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/jacketzc/Hoptern/internal/transfer"
)

func must(err error) {
	if err != nil {
		panic(err)
	}
}

func encode(v any) []byte {
	b, err := json.Marshal(v)
	must(err)
	return b
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func main() {
	if len(os.Args) != 4 || (os.Args[1] != "seed" && os.Args[1] != "check") {
		panic("expected seed|check CONFIG DATA")
	}
	seed, config, data := os.Args[1] == "seed", os.Args[2], os.Args[3]
	if seed {
		for _, dir := range []string{config, data} {
			must(os.MkdirAll(filepath.Dir(dir), 0700))
			must(os.Mkdir(dir, 0700)) // never replace existing data
		}
	}
	p := profile.Profile{ID: "demo", Name: "Loopback", Host: "127.0.0.1", User: "demo", Port: 22, Auth: "password"}
	m := profile.Mapping{ID: "rule", ProfileID: p.ID, Name: "Preview", Kind: profile.SOCKS, ListenIP: p.Host, Port: 1080}
	target := remote.Target{ID: p.ID, Host: p.Host, User: p.User, Port: p.Port, Auth: p.Auth}
	// Match the on-disk edit identity and leave a changed, unuploaded copy.
	identity := struct{ Route, HostKey, JumpKey, Remote string }{digest(encode(target)), "fixture", "", "/draft.txt"}
	edits := filepath.Join(data, "edits", digest(encode(identity)))
	metadata := encode(map[string]string{"Route": identity.Route, "HostKey": identity.HostKey, "Remote": identity.Remote, "Uploaded": digest(nil), "Original": digest(nil)})
	files := map[string]string{filepath.Join(edits, "copy.json"): string(metadata), filepath.Join(edits, "working.txt"): "pending draft"}
	if seed {
		d, lock, err := profile.Load(config)
		must(err)
		defer lock.Close()
		d.Profiles, d.Mappings = []profile.Profile{p}, []profile.Mapping{m}
		must(d.Save(config))
		must(os.MkdirAll(edits, 0700))
		for name, content := range files {
			must(os.WriteFile(name, []byte(content), 0600))
		}

		q, err := transfer.New(data, func(ctx context.Context, _ remote.Target) (transfer.Lease, error) {
			<-ctx.Done()
			return transfer.Lease{}, ctx.Err()
		})
		must(err)
		id, err := q.EnqueueTracked(transfer.Request{Target: target, Source: "/demo.txt", Destination: filepath.Join(data, "demo.txt")})
		must(err)
		must(q.Action(id, "pause", "", false))
		must(q.Close(context.Background()))
		return
	}
	// Read only. Opening a live store here could recreate missing files.
	for name, content := range files {
		b, err := os.ReadFile(name)
		must(err)
		if string(b) != content {
			panic("edit fixture changed")
		}
	}
	var saved profile.Data
	b, err := os.ReadFile(filepath.Join(config, "profiles.json"))
	must(err)
	must(json.Unmarshal(b, &saved))
	if len(saved.Profiles) != 1 || saved.Profiles[0] != p || len(saved.Mappings) != 1 || saved.Mappings[0] != m {
		panic("profile or mapping changed")
	}
	for _, name := range []string{"tasks.json", "tasks.json.bak"} {
		var manifest struct{ Records []transfer.Task }
		b, err := os.ReadFile(filepath.Join(data, "transfers", name))
		must(err)
		must(json.Unmarshal(b, &manifest))
		if len(manifest.Records) != 1 || manifest.Records[0].State != transfer.Paused || manifest.Records[0].Target != target {
			panic("transfer checkpoint changed")
		}
	}
}
