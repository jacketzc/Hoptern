package update

import (
	"os"
	"testing"
)

// Explicit opt-in only. Exercise production URLs, TLS, redirects and digest
// verification with the two native assets. Never launch either package.
func TestOfficialRelease(t *testing.T) {
	if os.Getenv("HOPTERN_TEST_UPDATES") != "1" {
		t.Skip("set HOPTERN_TEST_UPDATES=1 to check public GitHub assets")
	}
	c := New(t.TempDir(), t.TempDir(), "0.0.0", false)
	r, err := c.Check(t.Context(), true)
	if err != nil || r == nil {
		t.Fatal("expected an official release", err)
	}
	for _, kind := range []Kind{Installed, Portable} {
		t.Run(r.Name(kind), func(t *testing.T) {
			path, err := c.Download(t.Context(), r, kind, nil)
			if err != nil {
				t.Fatal(err)
			}
			if err := c.Reverify(t.Context(), path); err != nil {
				t.Fatal(err)
			}
			size, err := r.Package(kind)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("v%s verified %d bytes", r.Version(), size)
		})
	}
}
