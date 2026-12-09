package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pkg/sftp"

	sftpclient "stui/internal/sftp/client"
)

const (
	// DefaultBufferSize is the default chunk size for streaming file copies (64 KB).
	DefaultBufferSize = 64 * 1024
	// ProgressUpdateInterval is the maximum frequency of progress callback invocations.
	ProgressUpdateInterval = 100 * time.Millisecond
)

// TransferManager manages file and directory transfer operations between local and remote SFTP targets.
type TransferManager struct {
	client     *sftp.Client
	bufferSize int

	mu         sync.Mutex
	activeJobs map[string]*TransferJob
	jobCounter uint64
}

// NewTransferManager creates a new TransferManager for the given SFTP client.
func NewTransferManager(client *sftp.Client) *TransferManager {
	return &TransferManager{
		client:     client,
		bufferSize: DefaultBufferSize,
		activeJobs: make(map[string]*TransferJob),
	}
}

// SetBufferSize sets the streaming buffer chunk size.
func (tm *TransferManager) SetBufferSize(size int) {
	if size > 0 {
		tm.bufferSize = size
	}
}

// SetClient updates the active SFTP client instance.
func (tm *TransferManager) SetClient(client *sftp.Client) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.client = client
}

// Upload transfers a local file or directory to a remote destination path.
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

// Download transfers a remote file or directory to a local destination path.
func (tm *TransferManager) Download(ctx context.Context, remotePath, localPath string, callback ProgressCallback) (*TransferJob, error) {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()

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

// UploadFile transfers a single file from local to remote using atomic temporary file naming.
func (tm *TransferManager) UploadFile(ctx context.Context, localPath, remotePath string, callback ProgressCallback) (*TransferJob, error) {
	localFi, err := os.Stat(localPath)
	if err != nil {
		return nil, sftpclient.TranslateError(err)
	}

	// If remotePath is an existing directory, append the local base filename
	remoteDest := tm.resolveRemoteDestination(remotePath, filepath.Base(localPath))

	job := tm.createJob(TransferUpload, localPath, remoteDest, false, 1, localFi.Size())
	ctx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	tm.registerJob(job)
	defer tm.unregisterJob(job)

	job.State = StateRunning
	job.CurrentFile = filepath.Base(localPath)
	tm.notify(job, callback)

	err = tm.uploadSingleFile(ctx, localPath, remoteDest, localFi, job, callback)
	tm.finalizeJob(job, err, callback)

	return job, err
}

// DownloadFile transfers a single file from remote to local using atomic temporary file naming.
func (tm *TransferManager) DownloadFile(ctx context.Context, remotePath, localPath string, callback ProgressCallback) (*TransferJob, error) {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}

	remoteFi, err := client.Stat(remotePath)
	if err != nil {
		return nil, sftpclient.TranslateError(err)
	}

	// If localPath is an existing directory, append the remote base filename
	localDest := tm.resolveLocalDestination(localPath, path.Base(remotePath))

	job := tm.createJob(TransferDownload, remotePath, localDest, false, 1, remoteFi.Size())
	ctx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	tm.registerJob(job)
	defer tm.unregisterJob(job)

	job.State = StateRunning
	job.CurrentFile = path.Base(remotePath)
	tm.notify(job, callback)

	err = tm.downloadSingleFile(ctx, remotePath, localDest, remoteFi, job, callback)
	tm.finalizeJob(job, err, callback)

	return job, err
}

// UploadDirectory transfers an entire local directory tree to a remote directory recursively.
func (tm *TransferManager) UploadDirectory(ctx context.Context, localDir, remoteDir string, callback ProgressCallback) (*TransferJob, error) {
	totalFiles, totalBytes, err := countLocalFiles(localDir)
	if err != nil {
		return nil, err
	}

	remoteDest := remoteDir
	job := tm.createJob(TransferUpload, localDir, remoteDest, true, totalFiles, totalBytes)
	ctx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	tm.registerJob(job)
	defer tm.unregisterJob(job)

	job.State = StateRunning
	tm.notify(job, callback)

	err = filepath.WalkDir(localDir, func(curPath string, d fs.DirEntry, walkErr error) error {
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
			tm.mu.Lock()
			client := tm.client
			tm.mu.Unlock()
			if client == nil {
				return sftpclient.ErrConnectionLost
			}
			return client.MkdirAll(remoteSubPath)
		}

		fi, err := d.Info()
		if err != nil {
			return err
		}

		job.CurrentFile = rel
		tm.notify(job, callback)

		if err := tm.uploadSingleFile(ctx, curPath, remoteSubPath, fi, job, callback); err != nil {
			return err
		}

		job.CompletedFiles++
		tm.notify(job, callback)
		return nil
	})

	tm.finalizeJob(job, err, callback)
	return job, err
}

// DownloadDirectory transfers an entire remote directory tree to a local directory recursively.
func (tm *TransferManager) DownloadDirectory(ctx context.Context, remoteDir, localDir string, callback ProgressCallback) (*TransferJob, error) {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()
	if client == nil {
		return nil, sftpclient.ErrConnectionLost
	}

	totalFiles, totalBytes, err := countRemoteFiles(client, remoteDir)
	if err != nil {
		return nil, err
	}

	job := tm.createJob(TransferDownload, remoteDir, localDir, true, totalFiles, totalBytes)
	ctx, cancel := context.WithCancel(ctx)
	job.cancel = cancel
	tm.registerJob(job)
	defer tm.unregisterJob(job)

	job.State = StateRunning
	tm.notify(job, callback)

	walker := client.Walk(remoteDir)
	for walker.Step() {
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		if walker.Err() != nil {
			err = walker.Err()
			break
		}

		curRemotePath := walker.Path()
		rel, errRel := pathRel(remoteDir, curRemotePath)
		if errRel != nil {
			err = errRel
			break
		}

		curLocalPath := localDir
		if rel != "." {
			curLocalPath = filepath.Join(localDir, filepath.FromSlash(rel))
		}

		fi := walker.Stat()
		if fi.IsDir() {
			if mkErr := os.MkdirAll(curLocalPath, 0755); mkErr != nil {
				err = mkErr
				break
			}
			continue
		}

		job.CurrentFile = rel
		tm.notify(job, callback)

		if err = tm.downloadSingleFile(ctx, curRemotePath, curLocalPath, fi, job, callback); err != nil {
			break
		}

		job.CompletedFiles++
		tm.notify(job, callback)
	}

	tm.finalizeJob(job, err, callback)
	return job, err
}

func (tm *TransferManager) uploadSingleFile(ctx context.Context, localPath, remotePath string, fi os.FileInfo, job *TransferJob, callback ProgressCallback) error {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()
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

	// Atomic temporary write: target.stui.tmp
	tmpRemotePath := fmt.Sprintf("%s.stui-%d.tmp", remotePath, time.Now().UnixNano())
	dstFile, err := client.Create(tmpRemotePath)
	if err != nil {
		return fmt.Errorf("create remote temp file %q: %w", tmpRemotePath, sftpclient.TranslateError(err))
	}

	cleanup := func() {
		_ = dstFile.Close()
		_ = client.Remove(tmpRemotePath)
	}

	buf := make([]byte, tm.bufferSize)
	reader := &progressReader{
		r:        srcFile,
		ctx:      ctx,
		job:      job,
		callback: callback,
		lastUpd:  time.Now(),
	}

	_, copyErr := io.CopyBuffer(dstFile, reader, buf)
	if copyErr != nil {
		cleanup()
		if errors.Is(copyErr, context.Canceled) || ctx.Err() != nil {
			return context.Canceled
		}
		return fmt.Errorf("streaming copy upload failed: %w", sftpclient.TranslateError(copyErr))
	}

	if err := dstFile.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close remote temp file: %w", sftpclient.TranslateError(err))
	}

	// Atomically move temp file to destination
	// Remove existing target if rename doesn't overwrite
	_ = client.Remove(remotePath)
	if err := client.Rename(tmpRemotePath, remotePath); err != nil {
		cleanup()
		return fmt.Errorf("commit remote file %q: %w", remotePath, sftpclient.TranslateError(err))
	}

	// Preserve file mode permissions
	_ = client.Chmod(remotePath, fi.Mode())

	return nil
}

func (tm *TransferManager) downloadSingleFile(ctx context.Context, remotePath, localPath string, fi os.FileInfo, job *TransferJob, callback ProgressCallback) error {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()
	if client == nil {
		return sftpclient.ErrConnectionLost
	}

	srcFile, err := client.Open(remotePath)
	if err != nil {
		return fmt.Errorf("open remote file %q: %w", remotePath, sftpclient.TranslateError(err))
	}
	defer srcFile.Close()

	// Ensure local parent directory exists
	localParent := filepath.Dir(localPath)
	if localParent != "" && localParent != "." {
		if err := os.MkdirAll(localParent, 0755); err != nil {
			return fmt.Errorf("create local directory %q: %w", localParent, err)
		}
	}

	// Atomic temporary write: target.stui.tmp
	tmpLocalPath := fmt.Sprintf("%s.stui-%d.tmp", localPath, time.Now().UnixNano())
	dstFile, err := os.OpenFile(tmpLocalPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return fmt.Errorf("create local temp file %q: %w", tmpLocalPath, err)
	}

	cleanup := func() {
		_ = dstFile.Close()
		_ = os.Remove(tmpLocalPath)
	}

	buf := make([]byte, tm.bufferSize)
	reader := &progressReader{
		r:        srcFile,
		ctx:      ctx,
		job:      job,
		callback: callback,
		lastUpd:  time.Now(),
	}

	_, copyErr := io.CopyBuffer(dstFile, reader, buf)
	if copyErr != nil {
		cleanup()
		if errors.Is(copyErr, context.Canceled) || ctx.Err() != nil {
			return context.Canceled
		}
		return fmt.Errorf("streaming copy download failed: %w", sftpclient.TranslateError(copyErr))
	}

	if err := dstFile.Close(); err != nil {
		cleanup()
		return fmt.Errorf("close local temp file: %w", err)
	}

	// Atomically move temp file to destination
	if err := os.Rename(tmpLocalPath, localPath); err != nil {
		cleanup()
		return fmt.Errorf("commit local file %q: %w", localPath, err)
	}

	// Preserve file mode permissions
	_ = os.Chmod(localPath, fi.Mode())

	return nil
}

func (tm *TransferManager) resolveRemoteDestination(remotePath, baseName string) string {
	tm.mu.Lock()
	client := tm.client
	tm.mu.Unlock()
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

func (tm *TransferManager) createJob(t TransferType, src, dst string, isDir bool, totalFiles int, totalBytes int64) *TransferJob {
	id := fmt.Sprintf("job-%d-%d", atomic.AddUint64(&tm.jobCounter, 1), time.Now().Unix())
	return &TransferJob{
		ID:          id,
		Type:        t,
		Source:      src,
		Destination: dst,
		IsDirectory: isDir,
		TotalFiles:  totalFiles,
		TotalBytes:  totalBytes,
		State:       StatePending,
		StartTime:   time.Now(),
	}
}

func (tm *TransferManager) registerJob(job *TransferJob) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.activeJobs[job.ID] = job
}

func (tm *TransferManager) unregisterJob(job *TransferJob) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	delete(tm.activeJobs, job.ID)
}

func (tm *TransferManager) finalizeJob(job *TransferJob, err error, callback ProgressCallback) {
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
	}
	job.mu.Unlock()

	tm.notify(job, callback)
}

func (tm *TransferManager) notify(job *TransferJob, callback ProgressCallback) {
	if callback != nil {
		callback(job)
	}
}

// progressReader wraps an io.Reader to track transferred bytes, speed, ETA, and cancellation.
type progressReader struct {
	r        io.Reader
	ctx      context.Context
	job      *TransferJob
	callback ProgressCallback
	lastUpd  time.Time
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

		if shouldNotify && pr.callback != nil {
			pr.callback(pr.job)
		}
	}

	return n, err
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
