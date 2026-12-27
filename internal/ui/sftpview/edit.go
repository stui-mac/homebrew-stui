package sftpview

import (
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path"
	"path/filepath"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/pkg/sftp"

	"stui/internal/prefs"
	sftpclient "stui/internal/sftp/client"
)

// maxEditSize caps the remote file size accepted by the edit flow (10 MB by
// default, see TASK-sftp-file-operations Part 3).
const maxEditSize = 10 * 1024 * 1024

// editTempPattern names the temp directories holding downloaded edit copies.
const editTempPattern = "stui-edit-*"

// beginEdit validates the edit target and, when an editor preference exists,
// downloads the remote file into a temp directory and returns the command
// that prepares the handoff. When no preference is saved yet, it opens the
// editor picker modal first and defers the edit until a choice is made.
func (m *Model) beginEdit() tea.Cmd {
	if m.client == nil {
		m.setToast("SFTP connection lost", true)
		return nil
	}
	if m.activePane != PaneRemote {
		m.setToast("Edit action operates on the Remote pane", true)
		return nil
	}
	cur := m.remotePane.CurrentItem()
	if cur == nil || cur.IsParent {
		return nil
	}
	if cur.IsDir {
		m.setToast(fmt.Sprintf("Cannot edit directory %q", cur.Name), true)
		return nil
	}
	if cur.Size > maxEditSize {
		m.setToast(fmt.Sprintf("File too large to edit (%s > %s)", formatBytes(cur.Size), formatBytes(maxEditSize)), true)
		return nil
	}

	// Resolve the editor. No saved preference → ask first.
	p := m.getPrefs()
	detected := prefs.Detect()
	ed, fallback := prefs.Resolve(p.Editor, detected)
	if p.Editor == "" || fallback {
		if ed.ID == "" {
			m.setToast("No terminal editor found on PATH", true)
			return nil
		}
		if fallback {
			// Saved editor vanished; fall back but still let the user pick.
			m.setToast(fmt.Sprintf("Editor %q is no longer installed — pick one", p.Editor), true)
		}
		m.openEditorPick(detected, ed.ID, cur.Path)
		return nil
	}

	return m.prepareEditCmd(ed, cur)
}

// openEditorPick shows the editor picker modal. selectedID highlights the
// current choice (may be empty); pendingPath is the file to edit once a
// choice is made ("" when the modal only changes the preference).
func (m *Model) openEditorPick(detected []prefs.Editor, selectedID, pendingPath string) {
	m.editorChoices = detected
	m.editorPickCursor = 0
	for i, ed := range detected {
		if ed.ID == selectedID {
			m.editorPickCursor = i
			break
		}
	}
	m.pendingEdit = pendingPath
	m.modal = ModalEditorPick
}

// saveEditorPreference persists an editor choice and returns a notice for
// fallback cases. Saving is synchronous-ish but non-fatal: a broken settings
// file must not break editing.
func (m *Model) saveEditorPreference(ed prefs.Editor) {
	p := m.getPrefs()
	p.Editor = ed.ID
	if err := p.Save(); err != nil {
		log.Printf("[sftpview] failed to save editor preference: %v", err)
		m.setToast(fmt.Sprintf("Could not save editor preference: %v", err), true)
	} else {
		m.setToast(fmt.Sprintf("Editor set to %s", ed.Label), false)
	}
}

// prepareEditCmd downloads the remote file into a temp directory off the UI
// goroutine and reports the outcome via editPreparedMsg.
func (m Model) prepareEditCmd(ed prefs.Editor, item *FileItem) tea.Cmd {
	client := m.client
	remotePath := item.Path
	name := item.Name
	return func() tea.Msg {
		dir, err := os.MkdirTemp("", editTempPattern)
		if err != nil {
			return editPreparedMsg{remotePath: remotePath, err: fmt.Errorf("create temp dir: %w", err)}
		}
		localPath := filepath.Join(dir, name)

		// Stat before downloading so the change-detection baseline is the
		// state the copy was taken from.
		fi, err := client.Stat(remotePath)
		if err != nil {
			_ = os.RemoveAll(dir)
			return editPreparedMsg{remotePath: remotePath, err: sftpclient.TranslateError(err)}
		}

		if err := downloadRemoteFile(client, remotePath, localPath); err != nil {
			_ = os.RemoveAll(dir)
			return editPreparedMsg{remotePath: remotePath, err: sftpclient.TranslateError(err)}
		}

		// Stamp the local copy with the remote file's mtime so the
		// post-edit change detection (size + mtime) can tell "editor made no
		// changes" from "editor touched the file", instead of always seeing
		// the fresh download time as a modification.
		_ = os.Chtimes(localPath, fi.ModTime(), fi.ModTime())

		return editPreparedMsg{
			remotePath: remotePath,
			localPath:  localPath,
			dir:        dir,
			origSize:   fi.Size(),
			origMod:    fi.ModTime(),
		}
	}
}

// downloadRemoteFile streams a remote file into a local path directly over
// the SFTP connection (no transfer-manager queue needed for sync edits).
func downloadRemoteFile(client *sftp.Client, remotePath, localPath string) error {
	in, err := client.Open(remotePath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(localPath)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// launchEditorCmd builds the editor command (stdio attached to the terminal,
// working directory the temp dir) and hands the terminal over via
// tea.ExecProcess, mirroring the shellrunner.LaunchCmd pattern. The exit is
// reported as editFinishedMsg so the SFTP view owns the round-trip.
func (m Model) launchEditorCmd(ed prefs.Editor, msg editPreparedMsg) tea.Cmd {
	argv := ed.Command(msg.localPath)
	// stdio is inherited: tea.ExecProcess restores the terminal and runs the
	// program attached to it, so vim/nano render exactly like a shell launch.
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir = msg.dir

	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editFinishedMsg{
			remotePath: msg.remotePath,
			localPath:  msg.localPath,
			dir:        msg.dir,
			origSize:   msg.origSize,
			origMod:    msg.origMod,
			exitErr:    err,
		}
	})
}

// finishEdit handles the editor exit: uploads changed files back, cleans up
// or preserves the temp copy, and refreshes the remote listing.
func (m Model) finishEdit(msg editFinishedMsg) (Model, tea.Cmd) {
	var cmds []tea.Cmd

	// Track for cleanup-on-disconnect logging.
	m.editDir = ""

	if msg.exitErr != nil {
		status := "unknown error"
		var exitErr *exec.ExitError
		if errors.As(msg.exitErr, &exitErr) {
			status = fmt.Sprintf("status %d", exitErr.ExitCode())
		}
		log.Printf("[sftpview] editor exited with %s while editing %s; local copy kept at %s", status, msg.remotePath, msg.localPath)
		m.setToast(fmt.Sprintf("Editor exited with %s — local copy kept at %s", status, msg.localPath), true)
		return m, nil
	}

	// Clean exit: decide whether the file changed.
	local, err := os.Stat(msg.localPath)
	if err != nil {
		log.Printf("[sftpview] cannot stat edited copy %s: %v", msg.localPath, err)
		m.setToast(fmt.Sprintf("Edited copy vanished: %s", msg.localPath), true)
		return m, nil
	}

	changed := local.Size() != msg.origSize || !local.ModTime().Equal(msg.origMod)
	if !changed {
		_ = os.RemoveAll(msg.dir)
		m.setToast("No changes to upload", false)
		return m, nil
	}

	// Upload back: write beside the target then rename over it (best-effort
	// atomic). Handle remote-vanished and connection-lost specially.
	client := m.client
	remotePath := msg.remotePath
	dir := msg.dir
	localPath := msg.localPath

	uploadCmd := func() tea.Msg {
		if client == nil {
			return ShowToastMsg{Message: "SFTP connection lost — edited copy kept at " + localPath, IsError: true}
		}
		tmpRemote := remotePath + ".stui-edit-tmp"
		if _, err := client.Stat(remotePath); err != nil {
			if sftpclient.IsNotFound(err) {
				return ShowToastMsg{
					Message: fmt.Sprintf("Remote file %s vanished during edit — copy kept at %s", path.Base(remotePath), localPath),
					IsError: true,
				}
			}
			return ShowToastMsg{Message: "Upload failed: " + sftpclient.TranslateError(err).Error(), IsError: true}
		}

		if err := uploadEditedFile(client, localPath, tmpRemote, remotePath); err != nil {
			if sftpclient.IsConnectionLost(err) {
				return ShowToastMsg{Message: "SFTP connection lost during upload — edited copy kept at " + localPath, IsError: true}
			}
			return ShowToastMsg{Message: "Upload failed: " + sftpclient.TranslateError(err).Error(), IsError: true}
		}

		// Success: remove the temp copy and refresh the listing.
		_ = os.RemoveAll(dir)
		return editUploadedMsg{remotePath: remotePath}
	}

	cmds = append(cmds, func() tea.Msg { return uploadCmd() })
	return m, tea.Batch(cmds...)
}

// uploadEditedFile writes the local file to a temp remote name then renames
// it over the target.
func uploadEditedFile(client *sftp.Client, localPath, tmpRemote, remotePath string) error {
	in, err := os.Open(localPath)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := client.Create(tmpRemote)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = client.Remove(tmpRemote)
		return err
	}
	if err := out.Close(); err != nil {
		_ = client.Remove(tmpRemote)
		return err
	}
	// posix-rename@openssh.com replaces an existing target in one step; plain
	// RENAME refuses to overwrite on OpenSSH servers.
	if err := client.PosixRename(tmpRemote, remotePath); err != nil {
		_ = client.Remove(tmpRemote)
		return err
	}
	return nil
}

// editUploadedMsg reports a successful upload-back of an edited file.
type editUploadedMsg struct {
	remotePath string
}

// logEditDirOnDisconnect logs the location of a lingering temp edit dir so
// unsaved user work is not silently lost when the SFTP session goes away.
func (m *Model) logEditDirOnDisconnect() {
	if m.editDir != "" {
		log.Printf("[sftpview] SFTP disconnected while editing; temp copy preserved at %s", m.editDir)
	}
}
