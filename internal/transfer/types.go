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
	Unix             bool
	HostKey, JumpKey string
	Done             <-chan struct{}
	Release          func()
	CopyData         func(source, partial string, length int64) error
}
type Acquire func(context.Context, remote.Target) (Lease, error)
type Request struct {
	Target              remote.Target
	Upload              bool
	NameConflict        bool   `json:",omitempty"`
	SourceDir           bool   `json:",omitempty"`
	Source, Destination string // absolute paths including final name
	HostKey, JumpKey    string
	ExpectedDigest      string `json:",omitempty"` // approved editor snapshot
	EditOriginal        string `json:",omitempty"` // excluded from Save As, including retries
}

// Phase is transient. A recovered worker always starts fresh verification.
type Phase string

const (
	Publish        Phase = "publish"
	CheckPrefix    Phase = "prefix"
	CheckSource    Phase = "source"
	CheckStage     Phase = "staging"
	CheckPublished Phase = "published"
	CheckCleanup   Phase = "cleanup"
	CheckRecovery  Phase = "recovery"
	CheckOverwrite Phase = "overwrite"
	Replacing      Phase = "replacing"
)

type Task struct {
	download           *downloadStamp
	Phase              Phase  `json:"-"`
	InCommit           bool   `json:"-"`
	CanClean           bool   `json:"-"`
	UploadUnavailable  bool   `json:",omitempty"` // Retained for v1 manifest checksums.
	CanOverwrite       bool   `json:",omitempty"`
	RecheckUpload      bool   `json:",omitempty"` // metadata only, never consent
	PromptUpload       bool   `json:"-"`          // Unseen conflict from this run, never overwrite consent.
	ReviewID           string `json:"-"`
	ReplacementPending bool   `json:"-"`
	ReplacementDone    bool   `json:"-"`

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
