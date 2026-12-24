package update

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jacketzc/Hoptern/internal/storage"
)

type settings struct {
	Automatic          bool `json:"automatic"`
	Last, Retry, Later time.Time
	Skipped            string
}

type check struct {
	done   chan struct{}
	cancel context.CancelFunc
	manual bool
	result *Release
	err    error
}

// Client holds one installation's local state. Keep this outside profile backups.
type Client struct {
	file, cache, current string
	now                  func() time.Time
	timeout              time.Duration
	transport            http.RoundTripper

	mu       sync.Mutex
	prefs    settings
	active   *check
	download sync.Mutex
	lastFile verifiedFile
}

func New(dataDir, cacheDir, current string, packaged bool) *Client {
	c := &Client{
		file: filepath.Join(dataDir, "updates.json"), cache: filepath.Join(cacheDir, "updates"),
		current: current, now: time.Now, timeout: 10 * time.Second, transport: newTransport(),
	}
	b, err := os.ReadFile(c.file)
	switch {
	case errors.Is(err, os.ErrNotExist):
		c.prefs.Automatic = packaged
	case err != nil || json.Unmarshal(b, &c.prefs) != nil:
		c.prefs = settings{}
	}
	return c
}

func (c *Client) Automatic() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefs.Automatic
}

func (c *Client) save(p settings) error {
	b, err := json.Marshal(p)
	if err != nil || storage.Write(c.file, b) != nil {
		return ErrStore
	}
	c.prefs = p
	return nil
}

func (c *Client) SetAutomatic(enabled bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.prefs
	p.Automatic = enabled
	if err := c.save(p); err != nil {
		return err
	}
	if !enabled && c.active != nil && !c.active.manual {
		c.active.cancel()
	}
	return nil
}

func (c *Client) RemindLater() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.prefs
	p.Later = c.now().Add(24 * time.Hour)
	return c.save(p)
}

func (c *Client) Skip(r *Release) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	p := c.prefs
	p.Skipped = r.Version()
	return c.save(p)
}

func (c *Client) ShouldNotify(r *Release) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.prefs.Automatic && r != nil && c.prefs.Skipped != r.Version() && !c.now().Before(c.prefs.Later)
}

// Check joins concurrent callers. A nil release with no error means up to date.
// Reserve the automatic interval before networking so crashes cannot reset it.
func (c *Client) Check(ctx context.Context, manual bool) (*Release, error) {
	c.mu.Lock()
	now, p := c.now(), c.prefs
	if !manual && !p.Automatic {
		c.mu.Unlock()
		return nil, ErrDeferred
	}
	if f := c.active; f != nil {
		f.manual = f.manual || manual
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-f.done:
			return f.result, f.err
		}
	}
	if now.Before(p.Retry) {
		c.mu.Unlock()
		return nil, ErrLimited
	}
	if !manual {
		if now.Before(p.Last.Add(24*time.Hour)) || now.Before(p.Later) {
			c.mu.Unlock()
			return nil, ErrDeferred
		}
		p.Last = now
		if err := c.save(p); err != nil {
			c.mu.Unlock()
			return nil, err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	f := &check{done: make(chan struct{}), cancel: cancel, manual: manual}
	c.active = f
	c.mu.Unlock()

	data, err := c.read(ctx, latest, 2<<20)
	if err == nil {
		f.result, err = decodeRelease(data, c.current)
	}
	c.mu.Lock()
	f.err = err
	c.active = nil
	close(f.done)
	c.mu.Unlock()
	return f.result, err
}
