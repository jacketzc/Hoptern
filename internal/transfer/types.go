// Package transfer owns the file queue independently of workspace tabs.
package transfer

import (
	"context"
	"time"

	"github.com/jacketzc/Hoptern/internal/remote"
	"github.com/pkg/sftp"
)

type Lease struct {
	Client           *sftp.Client
	HostKey, JumpKey string
	Done             <-chan struct{}
	Release          func()
	CopyData         func(source, partial string, length int64) error
}
type Acquire func(context.Context, remote.Target) (Lease, error)
type Request struct {
	Target              remote.Target
	Upload              bool
	SourceDir           bool   `json:",omitempty"`
	Source, Destination string // absolute paths including final name
	HostKey, JumpKey    string
}
type Task struct {
	Request
	ID, Batch, Parent, State, Reason  string
	Size, Offset, Speed, ExistingSize int64
	Modified, ExistingModified        time.Time
	Directory                         bool

	// Per attempt, -1 until prefix verification or the first acknowledged
	// payload WriteAt respectively. Verification reads are never counted.
	VerifiedOffset, FirstWriteOffset int64
}

const (
	Queued       = "queued"
	Running      = "running"
	Verifying    = "verifying"
	Waiting      = "waiting"
	Paused       = "paused"
	Disconnected = "disconnected"
	Conflict     = "conflict"
	Failed       = "failed"
	Completed    = "completed"
	Canceled     = "canceled"
)
