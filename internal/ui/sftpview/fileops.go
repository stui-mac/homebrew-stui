package sftpview

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/pkg/sftp"

	sftpclient "stui/internal/sftp/client"
)

// isCrossDevice reports whether err is the EXDEV "cross-device link" failure
// returned by os.Rename when source and destination are on different
// filesystems.
func isCrossDevice(err error) bool {
	return errors.Is(err, syscall.EXDEV)
}

// fileOpKind names the intra-pane operations bound to the c/v keys.
type fileOpKind string

const (
	opCopy fileOpKind = "Copy"
	opMove fileOpKind = "Move"
)

// pendingFileOp is a copy/move operation awaiting overwrite confirmation.
type pendingFileOp struct {
	kind    fileOpKind
	pane    PaneType
	items   []FileItem
	destDir string
}

// existsAt reports whether the destination path already exists on the target
// system (local disk or remote server).
func (m *Model) existsAt(p PaneType, destPath string) (bool, error) {
	if p == PaneLocal {
		_, err := os.Lstat(destPath)
		if err == nil {
			return true, nil
		}
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if m.client == nil {
		return false, sftpclient.ErrConnectionLost
	}
	_, err := m.client.Stat(destPath)
	if err == nil {
		return true, nil
	}
	if sftpclient.IsNotFound(err) {
		return false, nil
	}
	return false, err
}

// prepareFileOp validates a copy/move of items into destDir before any
// operation runs. It returns the concrete command to execute, or a toast when
// the operation cannot (or should not) proceed. A single conflicting item
// raises the overwrite confirmation modal instead.
func (m *Model) prepareFileOp(kind fileOpKind, p PaneType, items []FileItem, destDir string) tea.Cmd {
	if m.client == nil && p == PaneRemote {
		m.setToast("SFTP connection lost", true)
		return nil
	}

	// Drop items that would land on themselves (already in the destination
	// directory) and refuse moving/copying a directory into itself or one of
	// its own subdirectories.
	var work []FileItem
	for _, it := range items {
		dest := joinPanePath(p, destDir, it.Name)
		if dest == it.Path {
			continue // already in place
		}
		if it.IsDir {
			base := trimPanePath(p, it.Path)
			if destDir == base || strings.HasPrefix(destDir, base+paneSep(p)) {
				m.setToast(fmt.Sprintf("Refused to %s %q into itself", strings.ToLower(string(kind)), it.Name), true)
				return nil
			}
		}
		work = append(work, it)
	}
	if len(work) == 0 {
		m.setToast(fmt.Sprintf("Nothing to %s: items already in the current directory", strings.ToLower(string(kind))), true)
		return nil
	}

	// Conflict detection.
	var conflicts []string
	for _, it := range work {
		dest := joinPanePath(p, destDir, it.Name)
		ok, err := m.existsAt(p, dest)
		if err != nil {
			m.setToast(fmt.Sprintf("%s failed: %v", kind, sftpclient.TranslateError(err)), true)
			return nil
		}
		if ok {
			conflicts = append(conflicts, it.Name)
		}
	}
	if len(conflicts) > 0 {
		if len(work) == 1 {
			// Single item: offer overwrite confirmation.
			m.modal = ModalConfirmOverwrite
			m.pendingOp = &pendingFileOp{kind: kind, pane: p, items: work, destDir: destDir}
			return nil
		}
		m.setToast(fmt.Sprintf("%s aborted: %q already exists at destination", kind, conflicts[0]), true)
		return nil
	}

	return m.fileOpCmd(p, kind, work, destDir)
}

// fileOpCmd performs the copy or move of items into destDir on a worker
// goroutine and reports the result through FileOpDoneMsg.
func (m Model) fileOpCmd(p PaneType, kind fileOpKind, items []FileItem, destDir string) tea.Cmd {
	client := m.client
	return func() tea.Msg {
		for _, it := range items {
			dest := joinPanePath(p, destDir, it.Name)
			var err error
			if p == PaneLocal {
				err = localCopyMove(kind, it.Path, dest, it.IsDir)
			} else {
				err = remoteCopyMove(client, kind, it.Path, dest, it.IsDir)
			}
			if err != nil {
				return FileOpDoneMsg{Pane: p, Op: string(kind), Path: dest, Err: sftpclient.TranslateError(err)}
			}
		}
		return FileOpDoneMsg{Pane: p, Op: string(kind), Err: nil}
	}
}

// paneSep returns the path separator for a pane's file system.
func paneSep(p PaneType) string {
	if p == PaneLocal {
		return string(os.PathSeparator)
	}
	return "/"
}

// joinPanePath joins destination directory and name with the pane's separator.
func joinPanePath(p PaneType, dir, name string) string {
	if p == PaneLocal {
		return filepath.Join(dir, name)
	}
	return path.Join(dir, name)
}

// trimPanePath cleans a path with the pane's separator conventions.
func trimPanePath(p PaneType, target string) string {
	if p == PaneLocal {
		return filepath.Clean(target)
	}
	return path.Clean(target)
}

// ---------------------------------------------------------------------------
// Local copy/move
// ---------------------------------------------------------------------------

// localCopyMove copies (kind=opCopy) or moves (kind=opMove) a local path.
// Directories are handled recursively; moves use os.Rename and fall back to
// copy+delete when source and destination live on different filesystems.
func localCopyMove(kind fileOpKind, src, dest string, isDir bool) error {
	if kind == opMove {
		if err := os.Rename(src, dest); err == nil {
			return nil
		} else if !isCrossDevice(err) {
			return err
		}
		// EXDEV: fall through to copy + remove.
	}

	if !isDir {
		return localCopyFile(src, dest)
	}

	// Recursive directory copy (also used for cross-device moves).
	return filepath.Walk(src, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		switch {
		case fi.IsDir():
			return os.MkdirAll(target, fi.Mode().Perm()|0700)
		case fi.Mode()&os.ModeSymlink != 0:
			linkTarget, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(linkTarget, target)
		default:
			return localCopyFile(p, target)
		}
	})
}

// localCopyFile streams src into dest, creating/truncating dest.
func localCopyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// ---------------------------------------------------------------------------
// Remote copy/move
// ---------------------------------------------------------------------------

// remoteCopyMove copies (kind=opCopy) or moves (kind=opMove) a remote path.
// Moves are a single server-side Rename (source and destination always share
// one filesystem within a pane). Copies stream over SFTP without round-tripping
// through the local disk; directories are copied recursively.
func remoteCopyMove(client *sftp.Client, kind fileOpKind, src, dest string, isDir bool) error {
	if client == nil {
		return sftpclient.ErrConnectionLost
	}
	if kind == opMove {
		return client.Rename(src, dest)
	}
	return remoteCopyRecursive(client, src, dest)
}

// remoteCopyRecursive copies a remote file or directory tree from src to dest.
func remoteCopyRecursive(client *sftp.Client, src, dest string) error {
	info, err := client.Stat(src)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return remoteCopyFile(client, src, dest)
	}

	if err := client.MkdirAll(dest); err != nil {
		// MkdirAll may race with a pre-existing dir; a plain Stat check keeps
		// genuine permission errors distinguishable.
		if _, serr := client.Stat(dest); serr != nil {
			return err
		}
	}

	entries, err := client.ReadDir(src)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		childSrc := path.Join(src, entry.Name())
		childDest := path.Join(dest, entry.Name())
		if err := remoteCopyRecursive(client, childSrc, childDest); err != nil {
			return err
		}
	}
	return nil
}

// remoteCopyFile streams a single remote file from src to dest, truncating
// any existing destination.
func remoteCopyFile(client *sftp.Client, src, dest string) error {
	in, err := client.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := client.Create(dest)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
