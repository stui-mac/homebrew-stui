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

	StartTime        time.Time
	DoneTime         time.Time
	SpeedBytesPerSec float64
	ETA              time.Duration

	mu     sync.RWMutex
	cancel context.CancelFunc
}

// Cancel triggers cancellation of the transfer job if it is in-flight.
func (j *TransferJob) Cancel() {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.cancel != nil {
		j.cancel()
	}
}

// Snapshot returns a shallow copy of the job's current progress values.
func (j *TransferJob) Snapshot() TransferJob {
	j.mu.RLock()
	defer j.mu.RUnlock()
	return TransferJob{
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
		StartTime:        j.StartTime,
		DoneTime:         j.DoneTime,
		SpeedBytesPerSec: j.SpeedBytesPerSec,
		ETA:              j.ETA,
	}
}

// ProgressCallback is invoked periodically as bytes are transferred.
type ProgressCallback func(job *TransferJob)
