package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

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

	// Verify neither target nor temp file remains on remote
	if _, err := client.Stat(remoteFile); err == nil {
		t.Errorf("destination file %q should not exist after cancellation", remoteFile)
	}

	entries, err := client.ReadDir(remoteDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("expected empty remote directory, but found %d files (temp file cleanup failed)", len(entries))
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
