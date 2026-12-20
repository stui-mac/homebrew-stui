package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"

	sftpclient "stui/internal/sftp/client"
)

const (
	// DefaultBufferSize is the chunk size for streaming file copies (64 KB).
	DefaultBufferSize = 64 * 1024
	// ProgressUpdateInterval is the maximum frequency of progress callback invocations.
	ProgressUpdateInterval = 100 * time.Millisecond

	// PartialSuffix marks the preserved temporary file of an interrupted
	// transfer. The name is deterministic (no timestamp) so a retry can find
	// and resume it even after the app crashed.
	PartialSuffix = ".stui-partial"
	// MetaSuffix marks the sidecar file stored next to a partial file. It
	// records the source identity (size + mtime) the partial was created
	// from, so a retry can verify the partial is still valid.
	MetaSuffix = ".stui-meta"

	// maxHistoryJobs caps the in-memory job history; oldest finished jobs are
	// evicted first.
	maxHistoryJobs = 200
	// defaultMaxConcurrent is how many queued jobs run at the same time.
	defaultMaxConcurrent = 2
)

// transferMeta is the sidecar record written next to a partial file. It
// captures the identity of the source at transfer start so a resume can tell
// whether the source still matches the preserved bytes.
type transferMeta struct {
	Type        TransferType `json:"type"`
	Source      string       `json:"source"`
	SourceSize  int64        `json:"sourceSize"`
	SourceMtime int64        `json:"sourceMtimeUnix"`
	CreatedAt   int64        `json:"createdAt"`
}

// TransferManager manages file and directory transfer operations between local and remote SFTP targets.
//
// Transfers can either run synchronously (Upload/Download and friends) or be
// submitted through the queue (Enqueue), in which case a scheduler goroutine
// runs at most SetMaxConcurrent jobs at a time. Interrupted transfers keep a
// deterministic partial file plus meta sidecar so Retry can resume them
// instead of starting over.
type TransferManager struct {
	client        *sftp.Client
	bufferSize    int
	maxConcurrent int

	mu      sync.Mutex
	jobs    []*TransferJob
	running map[string]bool
	queue   []string
	wake    chan struct{}
	done    chan struct{}
	closed  bool

	jobCounter uint64
}

// NewTransferManager creates a new TransferManager for the given SFTP client.
func NewTransferManager(client *sftp.Client) *TransferManager {
	tm := &TransferManager{
		client:        client,
		bufferSize:    DefaultBufferSize,
		maxConcurrent: defaultMaxConcurrent,
		running:       make(map[string]bool),
		wake:          make(chan struct{}, 1),
		done:          make(chan struct{}),
	}
	go tm.schedulerLoop()
	return tm
}

// SetBufferSize sets the streaming buffer chunk size.
func (tm *TransferManager) SetBufferSize(size int) {
	if size > 0 {
		tm.bufferSize = size
	}
}

// SetMaxConcurrent sets how many queued jobs may run simultaneously.
func (tm *TransferManager) SetMaxConcurrent(n int) {
	if n > 0 {
		tm.maxConcurrent = n
	}
}

// SetClient updates the active SFTP client instance.
func (tm *TransferManager) SetClient(client *sftp.Client) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.client = client
}

func (tm *TransferManager) getClient() *sftp.Client {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.client
}

// ---------------------------------------------------------------------------
// Queue scheduler
// ---------------------------------------------------------------------------

func (tm *TransferManager) schedulerLoop() {
	for {
		select {
		case <-tm.done:
			return
		case <-tm.wake:
			tm.drainQueue()
		}
	}
}

// signal wakes the scheduler; safe to call after Close.
func (tm *TransferManager) signal() {
	select {
	case tm.wake <- struct{}{}:
	default:
	}
}

// drainQueue starts queued jobs while concurrency slots are free.
func (tm *TransferManager) drainQueue() {
	for {
		tm.mu.Lock()
		if tm.closed || len(tm.queue) == 0 || len(tm.running) >= tm.maxConcurrent {
			tm.mu.Unlock()
			return
		}
		id := tm.queue[0]
		tm.queue = tm.queue[1:]
		job := tm.findJobLocked(id)
		tm.running[id] = true
		tm.mu.Unlock()

		if job != nil {
			go tm.runQueuedJob(job)
		}
	}
}

func (tm *TransferManager) runQueuedJob(job *TransferJob) {
	defer func() {
		tm.mu.Lock()
		delete(tm.running, job.ID)
		tm.mu.Unlock()
		tm.signal() // a slot freed up; start the next queued job
	}()

	job.mu.Lock()
	if job.State != StatePending {
		job.mu.Unlock()
		return
	}
	job.State = StateRunning
	job.mu.Unlock()
	tm.notify(job, job.callback)

	var err error
	if job.ctx.Err() != nil {
		err = job.ctx.Err()
	} else if job.IsDirectory {
		err = tm.runDirectoryJob(job)
	} else {
		err = tm.runFileJob(job)
	}
	tm.finalizeJob(job, err)
}

// ---------------------------------------------------------------------------
// Job lifecycle helpers
// ---------------------------------------------------------------------------

func (tm *TransferManager) findJobLocked(id string) *TransferJob {
	for _, j := range tm.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// findJob returns a pointer to the job with the given id, or nil.
func (tm *TransferManager) findJob(id string) *TransferJob {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	return tm.findJobLocked(id)
}

func (tm *TransferManager) createJob(ctx context.Context, t TransferType, src, dst string, isDir bool, totalFiles int, totalBytes int64) *TransferJob {
	jobCtx, cancel := context.WithCancel(ctx)
	id := fmt.Sprintf("job-%d-%d", atomic.AddUint64(&tm.jobCounter, 1), time.Now().Unix())
	job := &TransferJob{
		ID:          id,
		Type:        t,
		Source:      src,
		Destination: dst,
		IsDirectory: isDir,
		TotalFiles:  totalFiles,
		TotalBytes:  totalBytes,
		State:       StatePending,
		StartTime:   time.Now(),
		ctx:         jobCtx,
		cancel:      cancel,
	}

	tm.mu.Lock()
	tm.jobs = append(tm.jobs, job)
	tm.trimHistoryLocked()
	tm.mu.Unlock()

	return job
}

// trimHistoryLocked evicts oldest finished jobs once the history grows past
// the cap. Pending/running jobs are never evicted. Called with tm.mu held.
func (tm *TransferManager) trimHistoryLocked() {
	for len(tm.jobs) > maxHistoryJobs {
		evicted := -1
		for i, j := range tm.jobs {
			if j.State != StatePending && j.State != StateRunning {
				evicted = i
				break
			}
		}
		if evicted < 0 {
			return // everything is still active; keep growing
		}
		tm.jobs = append(tm.jobs[:evicted], tm.jobs[evicted+1:]...)
	}
}

func (tm *TransferManager) finalizeJob(job *TransferJob, err error) {
	job.mu.Lock()
	job.DoneTime = time.Now()
	if err != nil {
		if errors.Is(err, context.Canceled) {
			job.State = StateCancelled
		} else {
			job.State = StateFailed
			job.Err = err
		}
	} else {
		job.State = StateCompleted
		job.TransferredBytes = job.TotalBytes
		job.CompletedFiles = job.TotalFiles
		job.ETA = 0
		// Success consumed the partial file (if any).
		job.PartialPath = ""
		job.ResumableBytes = 0
		job.CanRetry = false
	}
	job.mu.Unlock()

	tm.notify(job, job.callback)
}

func (tm *TransferManager) notify(job *TransferJob, callback ProgressCallback) {
	if callback != nil {
		callback(job)
	}
}

// markPartial records that an interrupted transfer preserved a partial file.
// A preserved partial always counts as retryable: even a complete one simply
// commits on resume.
func (j *TransferJob) markPartial(partialPath string, preservedBytes, expectedTotal int64) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.PartialPath = partialPath
	j.ResumableBytes = preservedBytes
	j.CanRetry = preservedBytes > 0
}

func (j *TransferJob) clearPartial() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.PartialPath = ""
	j.ResumableBytes = 0
	j.CanRetry = false
}

// ---------------------------------------------------------------------------
// Public synchronous API (used by tests and directory transfers)
// ---------------------------------------------------------------------------

// Upload transfers a local file or directory tree to a remote target.
func (tm *TransferManager) Upload(ctx context.Context, localPath, remotePath string, callback ProgressCallback) (*TransferJob, error) {
	fi, err := os.Stat(localPath)
	if err != nil {
		return nil, fmt.Errorf("stat local path %q failed: %w", localPath, sftpclient.TranslateError(err))
	}

	if fi.IsDir() {
		return tm.UploadDirectory(ctx, localPath, remotePath, callback)
	}
	return tm.UploadFile(ctx, localPath, remotePath, callback)
}

// Download transfers a remote file or directory tree to a local target.
func (tm *TransferManager) Download(ctx context.Context, remotePath, localPath string, callback ProgressCallback) (*TransferJob, error) {
	client := tm.getClient()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}

	fi, err := client.Stat(remotePath)
	if err != nil {
		return nil, fmt.Errorf("stat remote path %q failed: %w", remotePath, sftpclient.TranslateError(err))
	}

	if fi.IsDir() {
		return tm.DownloadDirectory(ctx, remotePath, localPath, callback)
	}
	return tm.DownloadFile(ctx, remotePath, localPath, callback)
}

// UploadFile transfers a single local file to a remote path.
func (tm *TransferManager) UploadFile(ctx context.Context, localPath, remotePath string, callback ProgressCallback) (*TransferJob, error) {
	job, err := tm.prepareFileJob(ctx, TransferUpload, localPath, remotePath)
	if err != nil {
		return nil, err
	}
	job.callback = callback
	job.State = StateRunning
	tm.notify(job, callback)

	err = tm.runFileJob(job)
	tm.finalizeJob(job, err)
	return job, err
}

// DownloadFile transfers a single remote file to a local path.
func (tm *TransferManager) DownloadFile(ctx context.Context, remotePath, localPath string, callback ProgressCallback) (*TransferJob, error) {
	client := tm.getClient()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}

	job, err := tm.prepareFileJob(ctx, TransferDownload, remotePath, localPath)
	if err != nil {
		return nil, err
	}
	job.callback = callback
	job.State = StateRunning
	tm.notify(job, callback)

	err = tm.runFileJob(job)
	tm.finalizeJob(job, err)
	return job, err
}

// UploadDirectory transfers an entire local directory tree recursively.
// Completed files are re-sent on a retry unless an interrupted file left a
// resumable partial behind; whole-directory resume granularity is per file.
func (tm *TransferManager) UploadDirectory(ctx context.Context, localDir, remoteDir string, callback ProgressCallback) (*TransferJob, error) {
	job := tm.createJob(ctx, TransferUpload, localDir, remoteDir, true, 0, 0)
	job.callback = callback
	job.State = StateRunning
	tm.notify(job, callback)

	err := tm.runUploadDirectory(job)
	tm.finalizeJob(job, err)
	return job, err
}

// DownloadDirectory transfers an entire remote directory tree recursively.
func (tm *TransferManager) DownloadDirectory(ctx context.Context, remoteDir, localDir string, callback ProgressCallback) (*TransferJob, error) {
	client := tm.getClient()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}

	job := tm.createJob(ctx, TransferDownload, remoteDir, localDir, true, 0, 0)
	job.callback = callback
	job.State = StateRunning
	tm.notify(job, callback)

	err := tm.runDownloadDirectory(job)
	tm.finalizeJob(job, err)
	return job, err
}

// ---------------------------------------------------------------------------
// Queue API
// ---------------------------------------------------------------------------

// Enqueue submits a file or directory transfer to the job queue and returns
// immediately. The scheduler runs the job (and any retries) asynchronously;
// poll ListJobs for state updates. It rejects an enqueue when an identical
// transfer (same type, source, and resolved destination) is already pending
// or running, since concurrent writers would corrupt the shared partial file.
func (tm *TransferManager) Enqueue(t TransferType, src, dst string) (*TransferJob, error) {
	job, err := tm.prepareJob(context.Background(), t, src, dst)
	if err != nil {
		return nil, err
	}

	tm.mu.Lock()
	if tm.closed {
		tm.mu.Unlock()
		return nil, errors.New("transfer manager is closed")
	}
	if dup := tm.findActiveDuplicateLocked(job); dup != nil {
		tm.removeJobLocked(job.ID)
		tm.mu.Unlock()
		return nil, fmt.Errorf("%w (already %s: %s)", ErrDuplicateJob, dup.State, dup.ID)
	}
	// Same destination means the same partial file: retire any finished jobs
	// for this transfer so the queue shows one row per transfer target.
	tm.evictTerminalDuplicatesLocked(job)
	tm.queue = append(tm.queue, job.ID)
	tm.mu.Unlock()
	tm.signal()

	return job, nil
}

// ErrDuplicateJob is returned when an identical transfer is already pending
// or running.
var ErrDuplicateJob = errors.New("an identical transfer is already queued or running")

// evictTerminalDuplicatesLocked removes finished jobs transferring the same
// source to the same destination as job, so repeated retries of one transfer
// collapse into a single history row. Callers hold tm.mu.
func (tm *TransferManager) evictTerminalDuplicatesLocked(job *TransferJob) {
	kept := tm.jobs[:0]
	for _, other := range tm.jobs {
		if other.ID != job.ID &&
			other.State != StatePending && other.State != StateRunning &&
			other.Type == job.Type && other.Source == job.Source && other.Destination == job.Destination {
			continue // drop the stale finished duplicate
		}
		kept = append(kept, other)
	}
	tm.jobs = kept
}

// findActiveDuplicateLocked returns a pending or running job that transfers
// the same source to the same destination as job. Callers hold tm.mu.
func (tm *TransferManager) findActiveDuplicateLocked(job *TransferJob) *TransferJob {
	for _, other := range tm.jobs {
		if other.ID == job.ID {
			continue
		}
		if other.State != StatePending && other.State != StateRunning {
			continue
		}
		if other.Type == job.Type && other.Source == job.Source && other.Destination == job.Destination {
			return other
		}
	}
	return nil
}

// removeJobLocked drops a job from the history/queue bookkeeping. Callers hold tm.mu.
func (tm *TransferManager) removeJobLocked(id string) {
	for i, j := range tm.jobs {
		if j.ID == id {
			tm.jobs = append(tm.jobs[:i], tm.jobs[i+1:]...)
			break
		}
	}
	delete(tm.running, id)
	for i, qid := range tm.queue {
		if qid == id {
			tm.queue = append(tm.queue[:i], tm.queue[i+1:]...)
			break
		}
	}
}

// Retry re-submits a finished (cancelled or failed) job. If the interrupted
// transfer preserved a partial file whose source still matches, the retry
// resumes from it; otherwise it starts over. Returns the new job.
func (tm *TransferManager) Retry(jobID string) (*TransferJob, error) {
	old := tm.findJob(jobID)
	if old == nil {
		return nil, fmt.Errorf("job %q not found", jobID)
	}

	snap := old.Snapshot()
	if snap.State != StateCancelled && snap.State != StateFailed {
		return nil, fmt.Errorf("job %q is %s, only cancelled or failed jobs can be retried", jobID, snap.State)
	}

	job, err := tm.prepareJob(context.Background(), snap.Type, snap.Source, snap.Destination)
	if err != nil {
		return nil, err
	}
	job.RetryOf = jobID

	tm.mu.Lock()
	if tm.closed {
		tm.mu.Unlock()
		return nil, errors.New("transfer manager is closed")
	}
	if dup := tm.findActiveDuplicateLocked(job); dup != nil {
		tm.removeJobLocked(job.ID)
		tm.mu.Unlock()
		return nil, fmt.Errorf("%w (already %s: %s)", ErrDuplicateJob, dup.State, dup.ID)
	}
	tm.evictTerminalDuplicatesLocked(job)
	tm.queue = append(tm.queue, job.ID)
	tm.mu.Unlock()
	tm.signal()

	return job, nil
}

// CancelJob cancels a pending or running job by id, preserving any partial
// data for a later retry. It reports whether the job was found and active.
func (tm *TransferManager) CancelJob(jobID string) bool {
	job := tm.findJob(jobID)
	if job == nil {
		return false
	}
	job.mu.Lock()
	active := job.State == StatePending || job.State == StateRunning
	if active && job.cancel != nil {
		job.cancel()
	}
	job.mu.Unlock()

	// Drop it from the queue if it never started.
	if active {
		tm.mu.Lock()
		for i, id := range tm.queue {
			if id == jobID {
				tm.queue = append(tm.queue[:i], tm.queue[i+1:]...)
				break
			}
		}
		tm.mu.Unlock()
	}
	return active
}

// Discard cancels a job (if still active) and deletes any preserved partial
// data, then removes the job from the history.
func (tm *TransferManager) Discard(jobID string) error {
	job := tm.findJob(jobID)
	if job == nil {
		return fmt.Errorf("job %q not found", jobID)
	}

	tm.CancelJob(jobID)

	snap := job.Snapshot()
	if snap.PartialPath != "" {
		if err := tm.removePartial(snap.Type, snap.PartialPath); err != nil {
			return err
		}
	}

	tm.mu.Lock()
	tm.removeJobLocked(jobID)
	tm.mu.Unlock()
	return nil
}

// ClearFinished discards every finished (completed/failed/cancelled) job and
// deletes the partial data they preserved, sweeping stale rows out of the
// queue in one action. Pending and running jobs are untouched. It returns the
// number of jobs removed.
func (tm *TransferManager) ClearFinished() int {
	tm.mu.Lock()
	var victims []JobSnapshot
	for _, j := range tm.jobs {
		j.mu.RLock()
		finished := j.State != StatePending && j.State != StateRunning
		j.mu.RUnlock()
		if finished {
			victims = append(victims, j.Snapshot())
		}
	}
	tm.mu.Unlock()

	for _, v := range victims {
		if v.PartialPath != "" {
			_ = tm.removePartial(v.Type, v.PartialPath)
		}
	}

	tm.mu.Lock()
	for _, v := range victims {
		tm.removeJobLocked(v.ID)
	}
	tm.mu.Unlock()
	return len(victims)
}

// ListJobs returns snapshots of all known jobs: running first, then pending,
// then finished jobs newest-first.
func (tm *TransferManager) ListJobs() []JobSnapshot {
	tm.mu.Lock()
	defer tm.mu.Unlock()

	out := make([]JobSnapshot, 0, len(tm.jobs))
	// Iterate newest-first so the stable sort below keeps newest-first
	// ordering within each state group.
	for i := len(tm.jobs) - 1; i >= 0; i-- {
		out = append(out, tm.jobs[i].Snapshot())
	}
	sort.SliceStable(out, func(i, j int) bool {
		return statePriority(out[i].State) < statePriority(out[j].State)
	})
	return out
}

func statePriority(s TransferState) int {
	switch s {
	case StateRunning:
		return 0
	case StatePending:
		return 1
	default:
		return 2
	}
}

// Close cancels all pending and running jobs and stops the scheduler. The
// manager must not be used afterwards.
func (tm *TransferManager) Close() {
	tm.mu.Lock()
	if tm.closed {
		tm.mu.Unlock()
		return
	}
	tm.closed = true
	var actives []*TransferJob
	for _, j := range tm.jobs {
		j.mu.RLock()
		if j.State == StatePending || j.State == StateRunning {
			actives = append(actives, j)
		}
		j.mu.RUnlock()
	}
	tm.queue = nil
	tm.mu.Unlock()

	close(tm.done)
	for _, j := range actives {
		j.mu.Lock()
		if j.cancel != nil {
			j.cancel()
		}
		j.mu.Unlock()
	}
}

// ---------------------------------------------------------------------------
// Job preparation (shared by sync API, queue and retry)
// ---------------------------------------------------------------------------

// prepareJob validates the source and creates a pending job for either a file
// or a directory, resolving the destination the same way the sync API does.
func (tm *TransferManager) prepareJob(ctx context.Context, t TransferType, src, dst string) (*TransferJob, error) {
	if t == TransferUpload {
		fi, err := os.Stat(src)
		if err != nil {
			return nil, fmt.Errorf("stat local path %q failed: %w", src, sftpclient.TranslateError(err))
		}
		if fi.IsDir() {
			return tm.createJob(ctx, t, src, dst, true, 0, 0), nil
		}
		remoteDest := tm.resolveRemoteDestination(dst, filepath.Base(src))
		return tm.createJob(ctx, t, src, remoteDest, false, 1, fi.Size()), nil
	}

	client := tm.getClient()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}
	fi, err := client.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat remote path %q failed: %w", src, sftpclient.TranslateError(err))
	}
	if fi.IsDir() {
		return tm.createJob(ctx, t, src, dst, true, 0, 0), nil
	}
	localDest := tm.resolveLocalDestination(dst, path.Base(src))
	return tm.createJob(ctx, t, src, localDest, false, 1, fi.Size()), nil
}

// prepareFileJob is the single-file variant used by the synchronous API; it
// rejects directories so callers can dispatch them elsewhere.
func (tm *TransferManager) prepareFileJob(ctx context.Context, t TransferType, src, dst string) (*TransferJob, error) {
	if t == TransferUpload {
		fi, err := os.Stat(src)
		if err != nil {
			return nil, fmt.Errorf("stat local path %q failed: %w", src, sftpclient.TranslateError(err))
		}
		remoteDest := tm.resolveRemoteDestination(dst, filepath.Base(src))
		return tm.createJob(ctx, t, src, remoteDest, false, 1, fi.Size()), nil
	}

	client := tm.getClient()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}
	fi, err := client.Stat(src)
	if err != nil {
		return nil, fmt.Errorf("stat remote path %q failed: %w", src, sftpclient.TranslateError(err))
	}
	localDest := tm.resolveLocalDestination(dst, path.Base(src))
	return tm.createJob(ctx, t, src, localDest, false, 1, fi.Size()), nil
}

// ---------------------------------------------------------------------------
// Job execution
// ---------------------------------------------------------------------------

// runFileJob executes a single-file job, resuming from a preserved partial
// when the source still matches.
func (tm *TransferManager) runFileJob(job *TransferJob) error {
	if job.Type == TransferUpload {
		fi, err := os.Stat(job.Source)
		if err != nil {
			return fmt.Errorf("stat local source %q failed: %w", job.Source, sftpclient.TranslateError(err))
		}
		return tm.uploadSingleFile(job.ctx, job.Source, job.Destination, fi, job)
	}

	client := tm.getClient()
	if client == nil {
		return sftpclient.ErrConnectionLost
	}
	fi, err := client.Stat(job.Source)
	if err != nil {
		return fmt.Errorf("stat remote source %q failed: %w", job.Source, sftpclient.TranslateError(err))
	}
	return tm.downloadSingleFile(job.ctx, job.Source, job.Destination, fi, job)
}

// runDirectoryJob dispatches a directory job by type.
func (tm *TransferManager) runDirectoryJob(job *TransferJob) error {
	if job.Type == TransferUpload {
		return tm.runUploadDirectory(job)
	}
	return tm.runDownloadDirectory(job)
}

func (tm *TransferManager) runUploadDirectory(job *TransferJob) error {
	localDir, remoteDest := job.Source, job.Destination
	ctx := job.ctx

	totalFiles, totalBytes, err := countLocalFiles(localDir)
	if err != nil {
		return err
	}
	job.mu.Lock()
	job.TotalFiles, job.TotalBytes = totalFiles, totalBytes
	job.mu.Unlock()

	return filepath.WalkDir(localDir, func(curPath string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}

		rel, err := filepath.Rel(localDir, curPath)
		if err != nil {
			return err
		}

		// Calculate corresponding remote path using forward slashes
		remoteSubPath := remoteDest
		if rel != "." {
			remoteSubPath = path.Join(remoteDest, filepath.ToSlash(rel))
		}

		if d.IsDir() {
			client := tm.getClient()
			if client == nil {
				return sftpclient.ErrConnectionLost
			}
			return client.MkdirAll(remoteSubPath)
		}

		fi, err := d.Info()
		if err != nil {
			return err
		}

		job.mu.Lock()
		job.CurrentFile = rel
		job.mu.Unlock()
		tm.notify(job, job.callback)

		if err := tm.uploadSingleFile(ctx, curPath, remoteSubPath, fi, job); err != nil {
			return err
		}

		job.mu.Lock()
		job.CompletedFiles++
		job.mu.Unlock()
		tm.notify(job, job.callback)
		return nil
	})
}

func (tm *TransferManager) runDownloadDirectory(job *TransferJob) error {
	remoteDir, localDir := job.Source, job.Destination
	ctx := job.ctx

	client := tm.getClient()
	if client == nil {
		return sftpclient.ErrConnectionLost
	}

	totalFiles, totalBytes, err := countRemoteFiles(client, remoteDir)
	if err != nil {
		return err
	}
	job.mu.Lock()
	job.TotalFiles, job.TotalBytes = totalFiles, totalBytes
	job.mu.Unlock()

	walker := client.Walk(remoteDir)
	for walker.Step() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if walker.Err() != nil {
			return walker.Err()
		}

		curRemotePath := walker.Path()
		rel, errRel := pathRel(remoteDir, curRemotePath)
		if errRel != nil {
			return errRel
		}

		curLocalPath := localDir
		if rel != "." {
			curLocalPath = filepath.Join(localDir, filepath.FromSlash(rel))
		}

		fi := walker.Stat()
		if fi.IsDir() {
			if mkErr := os.MkdirAll(curLocalPath, 0755); mkErr != nil {
				return mkErr
			}
			continue
		}

		job.mu.Lock()
		job.CurrentFile = rel
		job.mu.Unlock()
		tm.notify(job, job.callback)

		if err = tm.downloadSingleFile(ctx, curRemotePath, curLocalPath, fi, job); err != nil {
			return err
		}

		job.mu.Lock()
		job.CompletedFiles++
		job.mu.Unlock()
		tm.notify(job, job.callback)
	}
	return nil
}

// ---------------------------------------------------------------------------
// Single-file transfer with partial preservation + resume
// ---------------------------------------------------------------------------

func (tm *TransferManager) uploadSingleFile(ctx context.Context, localPath, remotePath string, fi os.FileInfo, job *TransferJob) error {
	client := tm.getClient()
	if client == nil {
		return sftpclient.ErrConnectionLost
	}

	srcFile, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file %q: %w", localPath, sftpclient.TranslateError(err))
	}
	defer srcFile.Close()

	// Ensure remote parent directory exists
	remoteParent := path.Dir(remotePath)
	if remoteParent != "" && remoteParent != "." {
		_ = client.MkdirAll(remoteParent)
	}

	partialPath := remotePath + PartialSuffix
	metaPath := remotePath + MetaSuffix

	offset, resumable, err := tm.checkRemoteResume(client, fi, partialPath, metaPath)
	if err != nil {
		return err
	}

	var dstFile *sftp.File
	if resumable {
		dstFile, err = client.OpenFile(partialPath, os.O_WRONLY)
		if err != nil {
			return fmt.Errorf("open remote partial %q: %w", partialPath, sftpclient.TranslateError(err))
		}
	} else {
		dstFile, err = client.Create(partialPath)
		if err != nil {
			return fmt.Errorf("create remote temp file %q: %w", partialPath, sftpclient.TranslateError(err))
		}
		// Record source identity for a future resume; best-effort.
		tm.writeRemoteMeta(client, metaPath, job.Type, localPath, fi)
	}

	if offset > 0 {
		if _, seekErr := srcFile.Seek(offset, io.SeekStart); seekErr != nil {
			_ = dstFile.Close()
			return fmt.Errorf("seek local source %q: %w", localPath, seekErr)
		}
	}

	// Seed progress accounting with the resumed offset.
	job.mu.Lock()
	job.TransferredBytes = offset
	job.mu.Unlock()

	buf := make([]byte, tm.bufferSize)
	reader := &progressReader{
		r:       srcFile,
		ctx:     ctx,
		job:     job,
		lastUpd: time.Now(),
	}

	written, copyErr := tm.pumpToRemote(ctx, dstFile, reader, offset, buf)

	closeErr := dstFile.Close()
	if copyErr != nil || closeErr != nil {
		// Preserve the partial file so a retry can resume it.
		job.markPartial(partialPath, written, fi.Size())
		if copyErr != nil {
			if errors.Is(copyErr, context.Canceled) || ctx.Err() != nil {
				return context.Canceled
			}
			return fmt.Errorf("streaming copy upload failed: %w", sftpclient.TranslateError(copyErr))
		}
		return fmt.Errorf("close remote temp file: %w", closeErr)
	}

	// Atomically move temp file to destination
	// Remove existing target if rename doesn't overwrite
	_ = client.Remove(remotePath)
	if err := client.Rename(partialPath, remotePath); err != nil {
		job.markPartial(partialPath, written, fi.Size())
		return fmt.Errorf("commit remote file %q: %w", remotePath, sftpclient.TranslateError(err))
	}
	_ = client.Remove(metaPath)

	// Preserve file mode permissions
	_ = client.Chmod(remotePath, fi.Mode())

	job.clearPartial()
	return nil
}

func (tm *TransferManager) downloadSingleFile(ctx context.Context, remotePath, localPath string, fi os.FileInfo, job *TransferJob) error {
	client := tm.getClient()
	if client == nil {
		return sftpclient.ErrConnectionLost
	}

	// Ensure local parent directory exists
	localParent := filepath.Dir(localPath)
	if localParent != "" && localParent != "." {
		if err := os.MkdirAll(localParent, 0755); err != nil {
			return fmt.Errorf("create local directory %q: %w", localParent, err)
		}
	}

	partialPath := localPath + PartialSuffix
	metaPath := localPath + MetaSuffix

	offset, resumable := checkLocalResume(fi, partialPath, metaPath)

	srcFile, err := client.Open(remotePath)
	if err != nil {
		return fmt.Errorf("open remote file %q: %w", remotePath, sftpclient.TranslateError(err))
	}
	defer srcFile.Close()

	var dstFile *os.File
	if resumable {
		dstFile, err = os.OpenFile(partialPath, os.O_CREATE|os.O_WRONLY, 0644)
		if err == nil {
			_, err = dstFile.Seek(offset, io.SeekStart)
		}
		if err != nil {
			if dstFile != nil {
				_ = dstFile.Close()
			}
			return fmt.Errorf("open local partial %q: %w", partialPath, err)
		}
	} else {
		dstFile, err = os.OpenFile(partialPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return fmt.Errorf("create local temp file %q: %w", partialPath, err)
		}
		// Record source identity for a future resume; best-effort.
		writeLocalMeta(metaPath, job.Type, remotePath, fi)
	}

	if offset > 0 {
		job.mu.Lock()
		job.TransferredBytes = offset
		job.mu.Unlock()
	}

	// Resume reads start at the preserved offset via ranged ReadAt.
	var src io.Reader = srcFile
	if offset > 0 {
		src = &offsetReader{f: srcFile, off: offset}
	}

	buf := make([]byte, tm.bufferSize)
	reader := &progressReader{
		r:       src,
		ctx:     ctx,
		job:     job,
		lastUpd: time.Now(),
	}

	_, copyErr := io.CopyBuffer(dstFile, reader, buf)
	closeErr := dstFile.Close()

	if copyErr != nil || closeErr != nil {
		preserved := int64(0)
		if st, statErr := os.Stat(partialPath); statErr == nil {
			preserved = st.Size()
		}
		job.markPartial(partialPath, preserved, fi.Size())
		if copyErr != nil {
			if errors.Is(copyErr, context.Canceled) || ctx.Err() != nil {
				return context.Canceled
			}
			return fmt.Errorf("streaming copy download failed: %w", sftpclient.TranslateError(copyErr))
		}
		return fmt.Errorf("close local temp file: %w", closeErr)
	}

	// Atomically move temp file to destination
	if err := os.Rename(partialPath, localPath); err != nil {
		job.markPartial(partialPath, fi.Size(), fi.Size())
		return fmt.Errorf("commit local file %q: %w", localPath, err)
	}
	_ = os.Remove(metaPath)

	// Preserve file mode permissions
	_ = os.Chmod(localPath, fi.Mode())

	job.clearPartial()
	return nil
}

// pumpToRemote streams r into the remote file w, writing at the running
// offset so a resumed transfer appends instead of overwriting. The reader
// (a progressReader) handles cancellation and progress accounting. It returns
// the offset reached (bytes present in the remote file) alongside the error.
func (tm *TransferManager) pumpToRemote(ctx context.Context, w *sftp.File, r io.Reader, offset int64, buf []byte) (int64, error) {
	for {
		if err := ctx.Err(); err != nil {
			return offset, err
		}
		n, rerr := r.Read(buf)
		if n > 0 {
			if _, werr := w.WriteAt(buf[:n], offset); werr != nil {
				return offset, werr
			}
			offset += int64(n)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return offset, nil
			}
			return offset, rerr
		}
	}
}

// offsetReader adapts an sftp file's ranged ReadAt into a sequential reader
// starting at a preserved offset.
type offsetReader struct {
	f   *sftp.File
	off int64
}

func (o *offsetReader) Read(p []byte) (int, error) {
	n, err := o.f.ReadAt(p, o.off)
	o.off += int64(n)
	return n, err
}

// ---------------------------------------------------------------------------
// Resume verification + meta sidecars
// ---------------------------------------------------------------------------

// checkRemoteResume decides whether an upload can resume from the remote
// partial file. It validates the partial and its meta sidecar against the
// current source identity (size + mtime); anything inconsistent is deleted
// and the transfer restarts cleanly.
func (tm *TransferManager) checkRemoteResume(client *sftp.Client, fi os.FileInfo, partialPath, metaPath string) (offset int64, resumable bool, err error) {
	st, statErr := client.Stat(partialPath)
	if statErr != nil {
		return 0, false, nil // no partial: fresh start
	}
	if st.IsDir() || st.Size() == 0 {
		_ = client.Remove(partialPath)
		return 0, false, nil
	}
	if st.Size() > fi.Size() {
		tm.removePartialPair(client, partialPath, metaPath)
		return 0, false, nil
	}

	meta, metaErr := tm.readRemoteMeta(client, metaPath)
	if metaErr != nil || meta.SourceSize != fi.Size() || meta.SourceMtime != fi.ModTime().Unix() {
		// Source changed (or identity unknown): the preserved prefix may be
		// stale, start over.
		tm.removePartialPair(client, partialPath, metaPath)
		return 0, false, nil
	}
	return st.Size(), true, nil
}

// checkLocalResume is the download-side counterpart of checkRemoteResume:
// the partial lives locally next to the destination.
func checkLocalResume(fi os.FileInfo, partialPath, metaPath string) (offset int64, resumable bool) {
	st, err := os.Stat(partialPath)
	if err != nil || st.IsDir() || st.Size() == 0 {
		if err == nil && st.Size() == 0 {
			_ = os.Remove(partialPath)
		}
		return 0, false
	}
	if st.Size() > fi.Size() {
		removeLocalPartialPair(partialPath, metaPath)
		return 0, false
	}
	meta, metaErr := readLocalMeta(metaPath)
	if metaErr != nil || meta.SourceSize != fi.Size() || meta.SourceMtime != fi.ModTime().Unix() {
		removeLocalPartialPair(partialPath, metaPath)
		return 0, false
	}
	return st.Size(), true
}

func (tm *TransferManager) removePartial(t TransferType, partialPath string) error {
	metaPath := strings.TrimSuffix(partialPath, PartialSuffix) + MetaSuffix
	if t == TransferDownload {
		removeLocalPartialPair(partialPath, metaPath)
		return nil
	}
	client := tm.getClient()
	if client == nil {
		return nil
	}
	tm.removePartialPair(client, partialPath, metaPath)
	return nil
}

func (tm *TransferManager) removePartialPair(client *sftp.Client, partialPath, metaPath string) {
	_ = client.Remove(partialPath)
	_ = client.Remove(metaPath)
}

func removeLocalPartialPair(partialPath, metaPath string) {
	_ = os.Remove(partialPath)
	_ = os.Remove(metaPath)
}

func (tm *TransferManager) writeRemoteMeta(client *sftp.Client, metaPath string, t TransferType, source string, fi os.FileInfo) {
	data, err := json.Marshal(transferMeta{
		Type:        t,
		Source:      source,
		SourceSize:  fi.Size(),
		SourceMtime: fi.ModTime().Unix(),
		CreatedAt:   time.Now().Unix(),
	})
	if err != nil {
		return
	}
	f, err := client.OpenFile(metaPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(data)
}

func (tm *TransferManager) readRemoteMeta(client *sftp.Client, metaPath string) (*transferMeta, error) {
	f, err := client.Open(metaPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, err
	}
	var meta transferMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func writeLocalMeta(metaPath string, t TransferType, source string, fi os.FileInfo) {
	data, err := json.Marshal(transferMeta{
		Type:        t,
		Source:      source,
		SourceSize:  fi.Size(),
		SourceMtime: fi.ModTime().Unix(),
		CreatedAt:   time.Now().Unix(),
	})
	if err != nil {
		return
	}
	_ = os.WriteFile(metaPath, data, 0644)
}

func readLocalMeta(metaPath string) (*transferMeta, error) {
	data, err := os.ReadFile(metaPath)
	if err != nil {
		return nil, err
	}
	var meta transferMeta
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	return &meta, nil
}

func (tm *TransferManager) resolveRemoteDestination(remotePath, baseName string) string {
	client := tm.getClient()
	if client != nil {
		if fi, err := client.Stat(remotePath); err == nil && fi.IsDir() {
			return path.Join(remotePath, baseName)
		}
	}
	return remotePath
}

func (tm *TransferManager) resolveLocalDestination(localPath, baseName string) string {
	if fi, err := os.Stat(localPath); err == nil && fi.IsDir() {
		return filepath.Join(localPath, baseName)
	}
	return localPath
}

// ---------------------------------------------------------------------------
// Progress + helpers
// ---------------------------------------------------------------------------

// progressReader wraps an io.Reader to track transferred bytes, speed, ETA, and cancellation.
type progressReader struct {
	r       io.Reader
	ctx     context.Context
	job     *TransferJob
	lastUpd time.Time
}

func (pr *progressReader) Read(p []byte) (int, error) {
	if err := pr.ctx.Err(); err != nil {
		return 0, err
	}

	n, err := pr.r.Read(p)
	if n > 0 {
		pr.job.mu.Lock()
		pr.job.TransferredBytes += int64(n)
		elapsed := time.Since(pr.job.StartTime).Seconds()
		if elapsed > 0.05 {
			speed := float64(pr.job.TransferredBytes) / elapsed
			pr.job.SpeedBytesPerSec = speed
			remainingBytes := pr.job.TotalBytes - pr.job.TransferredBytes
			if speed > 0 && remainingBytes > 0 {
				pr.job.ETA = time.Duration(float64(remainingBytes)/speed) * time.Second
			} else {
				pr.job.ETA = 0
			}
		}

		now := time.Now()
		shouldNotify := now.Sub(pr.lastUpd) >= ProgressUpdateInterval || pr.job.TransferredBytes >= pr.job.TotalBytes
		if shouldNotify {
			pr.lastUpd = now
		}
		pr.job.mu.Unlock()

		if shouldNotify {
			pr.notifyProgress()
		}
	}

	return n, err
}

func (pr *progressReader) notifyProgress() {
	if pr.job.callback != nil {
		pr.job.callback(pr.job)
	}
}

func countLocalFiles(dir string) (int, int64, error) {
	var totalFiles int
	var totalBytes int64

	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			totalFiles++
			fi, err := d.Info()
			if err == nil {
				totalBytes += fi.Size()
			}
		}
		return nil
	})

	return totalFiles, totalBytes, err
}

func countRemoteFiles(client *sftp.Client, dir string) (int, int64, error) {
	var totalFiles int
	var totalBytes int64

	walker := client.Walk(dir)
	for walker.Step() {
		if walker.Err() != nil {
			return 0, 0, walker.Err()
		}
		fi := walker.Stat()
		if fi != nil && !fi.IsDir() {
			totalFiles++
			totalBytes += fi.Size()
		}
	}

	return totalFiles, totalBytes, nil
}

func pathRel(basepath, targpath string) (string, error) {
	// Normalize paths using forward slashes
	base := path.Clean(basepath)
	targ := path.Clean(targpath)
	if base == targ {
		return ".", nil
	}
	if strings.HasPrefix(targ, base+"/") {
		return strings.TrimPrefix(targ, base+"/"), nil
	}
	return targ, nil
}
