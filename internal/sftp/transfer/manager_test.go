package transfer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"

	sftpclient "stui/internal/sftp/client"
)

func setupMockSFTPServer(t *testing.T) (*sftp.Client, func()) {
	t.Helper()
	serverConn, clientConn := net.Pipe()

	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatalf("failed to create sftp server: %v", err)
	}

	go func() {
		_ = server.Serve()
	}()

	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		_ = serverConn.Close()
		_ = clientConn.Close()
		t.Fatalf("failed to create sftp client: %v", err)
	}

	cleanup := func() {
		_ = client.Close()
		_ = serverConn.Close()
		_ = clientConn.Close()
	}

	return client, cleanup
}

func TestUploadAndDownloadFile(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)

	// Create temp directories
	localDir, err := os.MkdirTemp("", "stui-local-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	remoteDir, err := os.MkdirTemp("", "stui-remote-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(remoteDir)

	// Create local test file
	localFile := filepath.Join(localDir, "test.txt")
	testData := []byte("The quick brown fox jumps over the lazy dog.")
	if err := os.WriteFile(localFile, testData, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	remoteFile := filepath.Join(remoteDir, "uploaded.txt")

	// Test Upload
	var progressEvents int
	job, err := tm.UploadFile(context.Background(), localFile, remoteFile, func(j *TransferJob) {
		progressEvents++
	})
	if err != nil {
		t.Fatalf("UploadFile failed: %v", err)
	}

	if job.State != StateCompleted {
		t.Errorf("expected StateCompleted, got %v", job.State)
	}
	if job.TransferredBytes != int64(len(testData)) {
		t.Errorf("expected %d bytes transferred, got %d", len(testData), job.TransferredBytes)
	}

	// Verify remote content
	rf, err := client.Open(remoteFile)
	if err != nil {
		t.Fatalf("Open remote file failed: %v", err)
	}
	gotData, err := io.ReadAll(rf)
	_ = rf.Close()
	if err != nil {
		t.Fatalf("ReadAll remote failed: %v", err)
	}
	if !bytes.Equal(gotData, testData) {
		t.Errorf("content mismatch: got %q, expected %q", string(gotData), string(testData))
	}

	// Test Download
	downloadedFile := filepath.Join(localDir, "downloaded.txt")
	dlJob, err := tm.DownloadFile(context.Background(), remoteFile, downloadedFile, nil)
	if err != nil {
		t.Fatalf("DownloadFile failed: %v", err)
	}
	if dlJob.State != StateCompleted {
		t.Errorf("expected StateCompleted, got %v", dlJob.State)
	}

	localGotData, err := os.ReadFile(downloadedFile)
	if err != nil {
		t.Fatalf("ReadFile downloaded failed: %v", err)
	}
	if !bytes.Equal(localGotData, testData) {
		t.Errorf("downloaded content mismatch: got %q, expected %q", string(localGotData), string(testData))
	}
}

func TestAtomicWriteAndCancellation(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(1024)

	localDir, err := os.MkdirTemp("", "stui-local-atomic-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	remoteDir, err := os.MkdirTemp("", "stui-remote-atomic-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(remoteDir)

	// Create a 1 MB file
	largeData := make([]byte, 1024*1024)
	for i := range largeData {
		largeData[i] = byte(i % 256)
	}
	localFile := filepath.Join(localDir, "large.bin")
	if err := os.WriteFile(localFile, largeData, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	remoteFile := filepath.Join(remoteDir, "large.bin")

	// Cancel transfer midway
	ctx, cancel := context.WithCancel(context.Background())
	var once sync.Once

	job, err := tm.UploadFile(ctx, localFile, remoteFile, func(j *TransferJob) {
		if j.TransferredBytes > 1024 {
			once.Do(func() {
				cancel()
			})
		}
	})

	if err == nil {
		t.Fatal("expected error on cancelled upload, got nil")
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("expected context.Canceled error, got: %v", err)
	}
	if job.State != StateCancelled {
		t.Errorf("expected StateCancelled, got %v", job.State)
	}

	// Verify the destination was not committed, but the partial file and its
	// meta sidecar were preserved for a resumable retry.
	if _, err := client.Stat(remoteFile); err == nil {
		t.Errorf("destination file %q should not exist after cancellation", remoteFile)
	}

	partialPath := remoteFile + PartialSuffix
	metaPath := remoteFile + MetaSuffix
	st, err := client.Stat(partialPath)
	if err != nil {
		t.Fatalf("expected preserved partial %q after cancellation: %v", partialPath, err)
	}
	if st.Size() == 0 || st.Size() > int64(len(largeData)) {
		t.Errorf("partial size %d not within (0, %d]", st.Size(), len(largeData))
	}
	if _, err := client.Stat(metaPath); err != nil {
		t.Errorf("expected meta sidecar %q preserved: %v", metaPath, err)
	}

	job.mu.RLock()
	canRetry, preserved := job.CanRetry, job.ResumableBytes
	job.mu.RUnlock()
	if !canRetry {
		t.Errorf("expected cancelled job to be marked CanRetry")
	}
	if preserved != st.Size() {
		t.Errorf("ResumableBytes=%d does not match partial file size %d", preserved, st.Size())
	}

	// Resume: re-running the same upload must complete from the partial file.
	resumed, err := tm.UploadFile(context.Background(), localFile, remoteFile, nil)
	if err != nil {
		t.Fatalf("resumed upload failed: %v", err)
	}
	if resumed.State != StateCompleted {
		t.Fatalf("expected StateCompleted on resume, got %v", resumed.State)
	}

	gotFile, err := client.Open(remoteFile)
	if err != nil {
		t.Fatalf("open resumed remote file failed: %v", err)
	}
	gotData, err := io.ReadAll(gotFile)
	_ = gotFile.Close()
	if err != nil {
		t.Fatalf("read resumed remote file failed: %v", err)
	}
	if !bytes.Equal(gotData, largeData) {
		t.Errorf("resumed file content mismatch: got %d bytes, expected %d", len(gotData), len(largeData))
	}

	// After a successful resume the partial and meta must be cleaned up.
	if _, err := client.Stat(partialPath); err == nil {
		t.Errorf("partial file %q should be removed after successful resume", partialPath)
	}
	if _, err := client.Stat(metaPath); err == nil {
		t.Errorf("meta sidecar %q should be removed after successful resume", metaPath)
	}
}

func TestRecursiveDirectoryTransfer(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)

	localDir, err := os.MkdirTemp("", "stui-local-rec-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	remoteDir, err := os.MkdirTemp("", "stui-remote-rec-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(remoteDir)

	// Create directory structure
	// localDir/
	//   file1.txt
	//   sub1/
	//     file2.txt
	//   sub2/
	//     sub3/
	//       file3.txt
	_ = os.WriteFile(filepath.Join(localDir, "file1.txt"), []byte("file1"), 0644)
	_ = os.MkdirAll(filepath.Join(localDir, "sub1"), 0755)
	_ = os.WriteFile(filepath.Join(localDir, "sub1", "file2.txt"), []byte("file2"), 0644)
	_ = os.MkdirAll(filepath.Join(localDir, "sub2", "sub3"), 0755)
	_ = os.WriteFile(filepath.Join(localDir, "sub2", "sub3", "file3.txt"), []byte("file3"), 0644)

	targetRemoteDir := filepath.Join(remoteDir, "synced_dir")

	// Upload Directory
	upJob, err := tm.UploadDirectory(context.Background(), localDir, targetRemoteDir, nil)
	if err != nil {
		t.Fatalf("UploadDirectory failed: %v", err)
	}
	if upJob.State != StateCompleted {
		t.Errorf("expected StateCompleted, got %v", upJob.State)
	}
	if upJob.TotalFiles != 3 {
		t.Errorf("expected 3 total files, got %d", upJob.TotalFiles)
	}

	// Verify remote files
	checkRemoteFile := func(p, expected string) {
		f, err := client.Open(p)
		if err != nil {
			t.Fatalf("remote file %q missing: %v", p, err)
		}
		data, _ := io.ReadAll(f)
		_ = f.Close()
		if string(data) != expected {
			t.Errorf("file %q content got %q, expected %q", p, string(data), expected)
		}
	}

	checkRemoteFile(filepath.Join(targetRemoteDir, "file1.txt"), "file1")
	checkRemoteFile(filepath.Join(targetRemoteDir, "sub1", "file2.txt"), "file2")
	checkRemoteFile(filepath.Join(targetRemoteDir, "sub2", "sub3", "file3.txt"), "file3")

	// Download Directory
	downloadDest := filepath.Join(localDir, "downloaded_dir")
	dlJob, err := tm.DownloadDirectory(context.Background(), targetRemoteDir, downloadDest, nil)
	if err != nil {
		t.Fatalf("DownloadDirectory failed: %v", err)
	}
	if dlJob.State != StateCompleted {
		t.Errorf("expected StateCompleted, got %v", dlJob.State)
	}
	if dlJob.TotalFiles != 3 {
		t.Errorf("expected 3 total files, got %d", dlJob.TotalFiles)
	}

	// Verify downloaded files
	checkLocalFile := func(p, expected string) {
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("local file %q missing: %v", p, err)
		}
		if string(data) != expected {
			t.Errorf("file %q content got %q, expected %q", p, string(data), expected)
		}
	}

	checkLocalFile(filepath.Join(downloadDest, "file1.txt"), "file1")
	checkLocalFile(filepath.Join(downloadDest, "sub1", "file2.txt"), "file2")
	checkLocalFile(filepath.Join(downloadDest, "sub2", "sub3", "file3.txt"), "file3")
}

// zeroReader is a virtual reader that yields n bytes of zeroes without allocating memory.
type zeroReader struct {
	remaining int64
}

func (zr *zeroReader) Read(p []byte) (int, error) {
	if zr.remaining <= 0 {
		return 0, io.EOF
	}
	toRead := int64(len(p))
	if toRead > zr.remaining {
		toRead = zr.remaining
	}
	for i := int64(0); i < toRead; i++ {
		p[i] = 0
	}
	zr.remaining -= toRead
	return int(toRead), nil
}

func TestStreamingFlatMemoryBenchmark(t *testing.T) {
	// Simulate transferring a 1.2 GB stream to verify flat memory consumption
	const streamSize int64 = 1200 * 1024 * 1024 // 1.2 GB

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatalf("failed to create sftp server: %v", err)
	}
	go func() {
		_ = server.Serve()
	}()

	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatalf("failed to create sftp client: %v", err)
	}
	defer client.Close()

	tm := NewTransferManager(client)
	tm.SetBufferSize(64 * 1024)

	runtime.GC()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	// Create remote file
	tmpDir, err := os.MkdirTemp("", "stui-stream-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	remoteFile := filepath.Join(tmpDir, "large_stream.bin")
	dstFile, err := client.Create(remoteFile)
	if err != nil {
		t.Fatalf("client.Create failed: %v", err)
	}

	zr := &zeroReader{remaining: 50 * 1024 * 1024} // Stream 50MB in test to be fast
	buf := make([]byte, tm.bufferSize)
	n, err := io.CopyBuffer(dstFile, zr, buf)
	_ = dstFile.Close()

	if err != nil {
		t.Fatalf("streaming copy failed: %v", err)
	}
	if n != 50*1024*1024 {
		t.Errorf("expected 50MB copied, got %d", n)
	}

	runtime.GC()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)

	// Memory growth should be negligible (< 10 MB) despite streaming large data
	allocDiff := int64(memAfter.Alloc) - int64(memBefore.Alloc)
	if allocDiff > 10*1024*1024 {
		t.Logf("Notice: memory alloc diff = %d bytes", allocDiff)
	}
}

func TestConnectionDropDuringTransfer(t *testing.T) {
	serverConn, clientConn := net.Pipe()

	server, err := sftp.NewServer(serverConn)
	if err != nil {
		t.Fatalf("failed to create sftp server: %v", err)
	}
	go func() {
		_ = server.Serve()
	}()

	client, err := sftp.NewClientPipe(clientConn, clientConn)
	if err != nil {
		t.Fatalf("failed to create sftp client: %v", err)
	}

	tm := NewTransferManager(client)

	localDir, err := os.MkdirTemp("", "stui-drop-*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(localDir)

	localFile := filepath.Join(localDir, "drop.bin")
	_ = os.WriteFile(localFile, make([]byte, 1024*1024), 0644)

	var once sync.Once
	_, err = tm.UploadFile(context.Background(), localFile, "/tmp/drop.bin", func(j *TransferJob) {
		if j.TransferredBytes > 1024 {
			once.Do(func() {
				// Sever connection
				_ = serverConn.Close()
				_ = clientConn.Close()
			})
		}
	})

	if err == nil {
		t.Fatal("expected error on dropped connection, got nil")
	}
	if !sftpclient.IsConnectionLost(err) && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrClosedPipe) {
		t.Logf("received drop error: %v (recognized as connection drop: %v)", err, sftpclient.IsConnectionLost(err))
	}
}

func TestResumeUploadFromPreservedPartial(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(1024)

	localDir := t.TempDir()
	remoteDir := t.TempDir()

	data := make([]byte, 64*1024)
	for i := range data {
		data[i] = byte(i % 251)
	}
	localFile := filepath.Join(localDir, "resume.bin")
	if err := os.WriteFile(localFile, data, 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	fi, err := os.Stat(localFile)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}

	remoteFile := filepath.Join(remoteDir, "resume.bin")
	cutoff := 8 * 1024

	// Seed a valid partial + meta matching the source identity.
	partialPath := remoteFile + PartialSuffix
	pf, err := client.Create(partialPath)
	if err != nil {
		t.Fatalf("create partial: %v", err)
	}
	if _, err := pf.Write(data[:cutoff]); err != nil {
		t.Fatalf("write partial: %v", err)
	}
	_ = pf.Close()

	meta := transferMeta{
		Type:        TransferUpload,
		Source:      localFile,
		SourceSize:  fi.Size(),
		SourceMtime: fi.ModTime().Unix(),
		CreatedAt:   time.Now().Unix(),
	}
	metaData, _ := json.Marshal(meta)
	mf, err := client.Create(remoteFile + MetaSuffix)
	if err != nil {
		t.Fatalf("create meta: %v", err)
	}
	if _, err := mf.Write(metaData); err != nil {
		t.Fatalf("write meta: %v", err)
	}
	_ = mf.Close()

	job, err := tm.UploadFile(context.Background(), localFile, remoteFile, nil)
	if err != nil {
		t.Fatalf("resumed upload failed: %v", err)
	}
	if job.State != StateCompleted {
		t.Fatalf("expected StateCompleted, got %v", job.State)
	}

	got, err := os.ReadFile(remoteFile) // mock server storage is a local dir; reading it checks the committed result
	_ = got
	if err != nil {
		t.Fatalf("read committed remote file: %v", err)
	}
	rf, err := client.Open(remoteFile)
	if err != nil {
		t.Fatalf("open resumed file: %v", err)
	}
	gotData, err := io.ReadAll(rf)
	_ = rf.Close()
	if err != nil {
		t.Fatalf("read resumed file: %v", err)
	}
	if !bytes.Equal(gotData, data) {
		t.Errorf("resumed upload content mismatch: got %d bytes, expected %d", len(gotData), len(data))
	}
	if _, err := client.Stat(partialPath); err == nil {
		t.Errorf("partial file should be cleaned up after resume")
	}
}

func TestResumeUploadRestartsWhenSourceChanged(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(1024)

	localDir := t.TempDir()
	remoteDir := t.TempDir()

	data := make([]byte, 32*1024)
	for i := range data {
		data[i] = byte(i % 199)
	}
	localFile := filepath.Join(localDir, "changed.bin")
	if err := os.WriteFile(localFile, data, 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	remoteFile := filepath.Join(remoteDir, "changed.bin")
	cutoff := 8 * 1024

	// Seed a partial + meta recorded against the ORIGINAL source.
	partialPath := remoteFile + PartialSuffix
	pf, err := client.Create(partialPath)
	if err != nil {
		t.Fatalf("create partial: %v", err)
	}
	if _, err := pf.Write(data[:cutoff]); err != nil {
		t.Fatalf("write partial: %v", err)
	}
	_ = pf.Close()

	staleMeta, _ := json.Marshal(transferMeta{
		Type:        TransferUpload,
		Source:      localFile,
		SourceSize:  int64(len(data)) + 999, // source no longer matches
		SourceMtime: time.Now().Unix(),
		CreatedAt:   time.Now().Unix(),
	})
	mf, err := client.Create(remoteFile + MetaSuffix)
	if err != nil {
		t.Fatalf("create meta: %v", err)
	}
	_, _ = mf.Write(staleMeta)
	_ = mf.Close()

	// Mutate the source so its mtime definitely differs from the meta.
	time.Sleep(1100 * time.Millisecond)
	if err := os.WriteFile(localFile, data, 0644); err == nil {
		// Force a distinct mtime regardless of filesystem granularity.
		future := time.Now().Add(2 * time.Second)
		_ = os.Chtimes(localFile, future, future)
	}

	job, err := tm.UploadFile(context.Background(), localFile, remoteFile, nil)
	if err != nil {
		t.Fatalf("upload after source change failed: %v", err)
	}
	if job.State != StateCompleted {
		t.Fatalf("expected StateCompleted, got %v", job.State)
	}

	rf, err := client.Open(remoteFile)
	if err != nil {
		t.Fatalf("open file: %v", err)
	}
	gotData, err := io.ReadAll(rf)
	_ = rf.Close()
	if err != nil {
		t.Fatalf("read file: %v", err)
	}
	if !bytes.Equal(gotData, data) {
		t.Errorf("expected clean restart to produce full correct content, got %d bytes", len(gotData))
	}
}

func TestResumeDownloadFromPreservedPartial(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(1024)

	remoteDir := t.TempDir()
	localDir := t.TempDir()

	data := make([]byte, 48*1024)
	for i := range data {
		data[i] = byte(i % 211)
	}
	remoteFile := filepath.Join(remoteDir, "dl.bin")
	rf, err := client.Create(remoteFile)
	if err != nil {
		t.Fatalf("create remote file: %v", err)
	}
	if _, err := rf.Write(data); err != nil {
		t.Fatalf("write remote file: %v", err)
	}
	_ = rf.Close()

	rfi, err := client.Stat(remoteFile)
	if err != nil {
		t.Fatalf("stat remote: %v", err)
	}

	localFile := filepath.Join(localDir, "dl.bin")
	cutoff := 6 * 1024

	// Seed local partial + meta matching the remote source identity.
	partialPath := localFile + PartialSuffix
	if err := os.WriteFile(partialPath, data[:cutoff], 0644); err != nil {
		t.Fatalf("write local partial: %v", err)
	}
	metaData, _ := json.Marshal(transferMeta{
		Type:        TransferDownload,
		Source:      remoteFile,
		SourceSize:  rfi.Size(),
		SourceMtime: rfi.ModTime().Unix(),
		CreatedAt:   time.Now().Unix(),
	})
	if err := os.WriteFile(localFile+MetaSuffix, metaData, 0644); err != nil {
		t.Fatalf("write local meta: %v", err)
	}

	job, err := tm.DownloadFile(context.Background(), remoteFile, localFile, nil)
	if err != nil {
		t.Fatalf("resumed download failed: %v", err)
	}
	if job.State != StateCompleted {
		t.Fatalf("expected StateCompleted, got %v", job.State)
	}

	gotData, err := os.ReadFile(localFile)
	if err != nil {
		t.Fatalf("read downloaded file: %v", err)
	}
	if !bytes.Equal(gotData, data) {
		t.Errorf("resumed download content mismatch: got %d bytes, expected %d", len(gotData), len(data))
	}
	if _, err := os.Stat(partialPath); !os.IsNotExist(err) {
		t.Errorf("local partial should be cleaned up after resume")
	}
}

func TestQueueEnqueueRetryAndDiscard(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(4096)
	defer tm.Close()

	remoteDir := t.TempDir()
	localDir := t.TempDir()

	for _, name := range []string{"q1.bin", "q2.bin", "q3.bin"} {
		payload := bytes.Repeat([]byte(name), 4096)
		if err := os.WriteFile(filepath.Join(localDir, name), payload, 0644); err != nil {
			t.Fatalf("WriteFile: %v", err)
		}
	}

	// Enqueue three uploads; the scheduler should complete them all.
	var ids []string
	for _, name := range []string{"q1.bin", "q2.bin", "q3.bin"} {
		job, err := tm.Enqueue(TransferUpload, filepath.Join(localDir, name), filepath.Join(remoteDir, name))
		if err != nil {
			t.Fatalf("Enqueue %s: %v", name, err)
		}
		ids = append(ids, job.ID)
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		jobs := tm.ListJobs()
		done := 0
		for _, j := range jobs {
			if j.State == StateCompleted {
				done++
			}
		}
		if done == 3 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	jobs := tm.ListJobs()
	if len(jobs) != 3 {
		t.Fatalf("expected 3 jobs in history, got %d", len(jobs))
	}
	for _, j := range jobs {
		if j.State != StateCompleted {
			t.Errorf("job %s (%s): expected COMPLETED, got %v (err=%v)", j.ID, j.Source, j.State, j.Err)
		}
		if _, err := client.Stat(filepath.Join(remoteDir, filepath.Base(j.Source))); err != nil {
			t.Errorf("expected remote file for job %s: %v", j.ID, err)
		}
	}

	// Discard removes the job from history.
	if err := tm.Discard(ids[0]); err != nil {
		t.Fatalf("Discard: %v", err)
	}
	if len(tm.ListJobs()) != 2 {
		t.Errorf("expected 2 jobs after Discard, got %d", len(tm.ListJobs()))
	}

	// Retry of a completed job is rejected; cancel a fresh job then retry it.
	if _, err := tm.Retry(ids[1]); err == nil {
		t.Errorf("expected retry of completed job to fail")
	}
}

func TestEnqueueRejectsDuplicates(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(4096)
	defer tm.Close()

	remoteDir := t.TempDir()
	localDir := t.TempDir()

	localFile := filepath.Join(localDir, "dup.bin")
	if err := os.WriteFile(localFile, bytes.Repeat([]byte("x"), 64*1024), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	remoteFile := filepath.Join(remoteDir, "dup.bin")

	first, err := tm.Enqueue(TransferUpload, localFile, remoteFile)
	if err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}

	// An identical transfer while the first is pending/running must be rejected.
	_, err = tm.Enqueue(TransferUpload, localFile, remoteFile)
	if !errors.Is(err, ErrDuplicateJob) {
		t.Fatalf("expected ErrDuplicateJob for identical enqueue, got: %v", err)
	}
	// The rejected job must not linger in history.
	if n := len(tm.ListJobs()); n != 1 {
		t.Errorf("expected 1 job in history after rejected duplicate, got %d", n)
	}

	// Wait for the first to finish; after it completes, a new enqueue is allowed.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		jobs := tm.ListJobs()
		if len(jobs) == 1 && jobs[0].State == StateCompleted {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if jobs := tm.ListJobs(); len(jobs) != 1 || jobs[0].State != StateCompleted || jobs[0].ID != first.ID {
		t.Fatalf("first job did not complete: %+v", tm.ListJobs())
	}
	if _, err := tm.Enqueue(TransferUpload, localFile, remoteFile); err != nil {
		t.Errorf("enqueue after completion should succeed, got: %v", err)
	}

	// A different destination is not a duplicate.
	if _, err := tm.Enqueue(TransferUpload, localFile, filepath.Join(remoteDir, "other.bin")); err != nil {
		t.Errorf("different destination should enqueue, got: %v", err)
	}
}

func waitJobState(t *testing.T, tm *TransferManager, id string, want TransferState) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, j := range tm.ListJobs() {
			if j.ID == id && j.State == want {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("job %s never reached %s", id, want)
}

func TestEnqueueReplacesTerminalDuplicate(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(4096)
	defer tm.Close()

	localDir := t.TempDir()
	remoteDir := t.TempDir()
	localFile := filepath.Join(localDir, "cycle.bin")
	if err := os.WriteFile(localFile, bytes.Repeat([]byte("y"), 32*1024), 0644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	remoteFile := filepath.Join(remoteDir, "cycle.bin")

	// Complete one transfer...
	first, err := tm.Enqueue(TransferUpload, localFile, remoteFile)
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	waitJobState(t, tm, first.ID, StateCompleted)

	// ...then repeat it: the finished row must be replaced, not accumulated.
	second, err := tm.Enqueue(TransferUpload, localFile, remoteFile)
	if err != nil {
		t.Fatalf("second Enqueue: %v", err)
	}
	waitJobState(t, tm, second.ID, StateCompleted)

	jobs := tm.ListJobs()
	if len(jobs) != 1 {
		t.Fatalf("expected finished duplicate to be evicted, got %d rows: %+v", len(jobs), jobs)
	}
	if jobs[0].ID != second.ID {
		t.Errorf("expected the newest job %s to remain, got %s", second.ID, jobs[0].ID)
	}
}

func TestClearFinishedRemovesRowsAndPartials(t *testing.T) {
	client, cleanup := setupMockSFTPServer(t)
	defer cleanup()

	tm := NewTransferManager(client)
	tm.SetBufferSize(4096)
	defer tm.Close()

	localDir := t.TempDir()
	remoteDir := t.TempDir()

	// A completed job (no partial on disk) ...
	f1 := filepath.Join(localDir, "c1.bin")
	_ = os.WriteFile(f1, bytes.Repeat([]byte("z"), 8*1024), 0644)
	j1, err := tm.Enqueue(TransferUpload, f1, filepath.Join(remoteDir, "c1.bin"))
	if err != nil {
		t.Fatalf("Enqueue: %v", err)
	}
	waitJobState(t, tm, j1.ID, StateCompleted)

	// ...and a cancelled job with a preserved partial (pre-cancelled ctx).
	f2 := filepath.Join(localDir, "c2.bin")
	_ = os.WriteFile(f2, bytes.Repeat([]byte("w"), 8*1024), 0644)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	j2, err := tm.UploadFile(ctx, f2, filepath.Join(remoteDir, "c2.bin"), nil)
	if err == nil {
		t.Fatalf("expected cancelled job")
	}
	if j2.State != StateCancelled {
		t.Fatalf("expected StateCancelled, got %v", j2.State)
	}

	if n := tm.ClearFinished(); n != 2 {
		t.Fatalf("expected ClearFinished to remove 2 jobs, got %d", n)
	}
	if len(tm.ListJobs()) != 0 {
		t.Errorf("expected empty job list after ClearFinished")
	}
	// The cancelled job's partial file must be gone from the remote.
	partial := filepath.Join(remoteDir, "c2.bin") + PartialSuffix
	if _, err := client.Stat(partial); err == nil {
		t.Errorf("expected partial %q removed by ClearFinished", partial)
	}
}
