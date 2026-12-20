package transfer

import (
	"context"
	"sync"
	"time"
)

// TransferType indicates whether the transfer is an upload or a download.
type TransferType string

const (
	TransferUpload   TransferType = "UPLOAD"
	TransferDownload TransferType = "DOWNLOAD"
)

// TransferState represents the lifecycle phase of a transfer job.
type TransferState string

const (
	StatePending   TransferState = "PENDING"
	StateRunning   TransferState = "RUNNING"
	StateCompleted TransferState = "COMPLETED"
	StateFailed    TransferState = "FAILED"
	StateCancelled TransferState = "CANCELLED"
)

// TransferJob encapsulates state, progress, and control handles for a file or directory transfer operation.
type TransferJob struct {
	ID               string
	Type             TransferType
	Source           string
	Destination      string
	IsDirectory      bool
	TotalFiles       int
	CompletedFiles   int
	CurrentFile      string
	TotalBytes       int64
	TransferredBytes int64
	State            TransferState
	Err              error
	RetryOf          string // ID of the job this one retries, when applicable

	// PartialPath is the on-disk (or on-remote) path of the preserved partial
	// file after an interrupted transfer, empty when nothing was kept.
	PartialPath string
	// ResumableBytes is the number of bytes preserved in PartialPath.
	ResumableBytes int64
	// CanRetry reports whether a retry of this job could resume from
	// PartialPath instead of starting over.
	CanRetry bool

	StartTime        time.Time
	DoneTime         time.Time
	SpeedBytesPerSec float64
	ETA              time.Duration

	mu     sync.RWMutex
	cancel context.CancelFunc

	// ctx is the job-scoped cancellable context; it exists from job creation
	// so a queued job can be cancelled before it ever starts.
	ctx context.Context
	// callback receives progress notifications, if any.
	callback ProgressCallback
}

// JobSnapshot is a point-in-time copy of a transfer job's observable state.
// It carries no locks and is safe to copy, range over, and hand to the UI.
type JobSnapshot struct {
	ID               string
	Type             TransferType
	Source           string
	Destination      string
	IsDirectory      bool
	TotalFiles       int
	CompletedFiles   int
	CurrentFile      string
	TotalBytes       int64
	TransferredBytes int64
	State            TransferState
	Err              error
	RetryOf          string

	// PartialPath is the path of the preserved partial file after an
	// interrupted transfer, empty when nothing was kept.
	PartialPath string
	// ResumableBytes is the number of bytes preserved in PartialPath.
	ResumableBytes int64
	// CanRetry reports whether a retry could resume from PartialPath.
	CanRetry bool

	StartTime        time.Time
	DoneTime         time.Time
	SpeedBytesPerSec float64
	ETA              time.Duration
}

// Cancel triggers cancellation of the transfer job if it is in-flight.
func (j *TransferJob) Cancel() {
	j.mu.RLock()
	cancel := j.cancel
	j.mu.RUnlock()
	if cancel != nil {
		cancel()
	}
}

// Snapshot returns a lock-free copy of the job's current observable state.
func (j *TransferJob) Snapshot() JobSnapshot {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return JobSnapshot{
		ID:               j.ID,
		Type:             j.Type,
		Source:           j.Source,
		Destination:      j.Destination,
		IsDirectory:      j.IsDirectory,
		TotalFiles:       j.TotalFiles,
		CompletedFiles:   j.CompletedFiles,
		CurrentFile:      j.CurrentFile,
		TotalBytes:       j.TotalBytes,
		TransferredBytes: j.TransferredBytes,
		State:            j.State,
		Err:              j.Err,
		RetryOf:          j.RetryOf,
		PartialPath:      j.PartialPath,
		ResumableBytes:   j.ResumableBytes,
		CanRetry:         j.CanRetry,
		StartTime:        j.StartTime,
		DoneTime:         j.DoneTime,
		SpeedBytesPerSec: j.SpeedBytesPerSec,
		ETA:              j.ETA,
	}
}

// ProgressCallback is invoked periodically as bytes are transferred.
type ProgressCallback func(job *TransferJob)
