package app

import (
	"os"
	"path/filepath"
	"testing"

	"stui/internal/sshconfig"
	"stui/internal/ui/sftpview"
)

// newAppOnSFTP builds an app on the SFTP screen with a session whose view has
// a loaded local pane (remote stays unloaded; no SFTP client in tests).
func newAppOnSFTP(t *testing.T) (*AppModel, string) {
	t.Helper()
	app := New(AppConfig{ConfigPath: "/nonexistent-config"})
	t.Cleanup(func() { _ = app.Shutdown() })

	dir := t.TempDir()
	// The folder must exist on disk: navigating loads its real listing.
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0755); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}
	view := sftpview.New(nil, "test-host", dir, "", 100, 30)
	view, _ = view.Update(sftpview.DirLoadedMsg{
		Pane: sftpview.PaneLocal,
		Path: dir,
		Items: []sftpview.FileItem{
			{Name: "..", Path: filepath.Dir(dir), IsDir: true, IsParent: true},
			{Name: "a.txt", Path: filepath.Join(dir, "a.txt")},
			{Name: "sub", Path: filepath.Join(dir, "sub"), IsDir: true},
		},
	})

	app.Sessions["web1"] = &ServerSession{
		Host:       sshconfig.HostEntry{Alias: "web1"},
		SFTPView:   view,
		HasSFTP:    true,
		LastScreen: ScreenSFTP,
	}
	app.ActiveHost = "web1"
	app.ActiveScreen = ScreenSFTP
	return app, dir
}

func TestSFTPMouseClickBoxMarksItem(t *testing.T) {
	app, dir := newAppOnSFTP(t)

	// Items start at view row 3 (".." first); "a.txt" is the second item.
	// Screen row = view row + 1 for the app header. Local mark column = 1.
	_, cmd := app.Update(clickAt(2, 1+4))
	if cmd != nil {
		t.Fatalf("expected no command from a mark toggle")
	}

	sess := app.Sessions["web1"]
	if _, ok := sess.SFTPView.ActivePane().Selected[filepath.Join(dir, "a.txt")]; !ok {
		t.Errorf("expected a.txt marked after box click, got %v", sess.SFTPView.ActivePane().Selected)
	}
}

func TestSFTPMouseClickFolderNavigates(t *testing.T) {
	app, dir := newAppOnSFTP(t)

	// "sub" is the third item: view row 5, name area of the local pane.
	_, cmd := app.Update(clickAt(8, 1+5))
	if cmd == nil {
		t.Fatalf("expected a navigation command from the folder click")
	}

	// Feed the emitted DirLoadedMsg back through Update, like the runtime.
	app.Update(cmd())

	sess := app.Sessions["web1"]
	if got := sess.SFTPView.ActivePane().CurrentPath; got != filepath.Join(dir, "sub") {
		t.Errorf("CurrentPath = %q, want %q", got, filepath.Join(dir, "sub"))
	}
}

func TestSFTPMouseClickIgnoredOffSFTP(t *testing.T) {
	app, _ := newAppOnSFTP(t)
	app.ActiveScreen = ScreenHostList

	app.Update(clickAt(2, 5))

	sess := app.Sessions["web1"]
	if len(sess.SFTPView.ActivePane().Selected) != 0 {
		t.Errorf("expected no marking off the SFTP screen")
	}
}
