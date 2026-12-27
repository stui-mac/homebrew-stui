package prefs

import (
	"os"
	"path/filepath"
	"testing"
)

// fakeBinDir creates a directory containing empty executables for the given
// names and points PATH at it, so detection probes see a controlled world.
func fakeBinDir(t *testing.T, names ...string) {
	t.Helper()
	dir := t.TempDir()
	for _, n := range names {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
}

func clearEditorEnv(t *testing.T) {
	t.Helper()
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
}

func TestDetectOffersInstalledEditors(t *testing.T) {
	fakeBinDir(t, "nvim", "nano")
	clearEditorEnv(t)

	detected := Detect()
	ids := map[string]bool{}
	for _, ed := range detected {
		ids[ed.ID] = true
	}
	if !ids["nvim"] || !ids["nano"] {
		t.Errorf("expected nvim and nano offered, got %v", detected)
	}
	// Probe order preserved: nvim is before nano in knownEditors.
	if detected[0].ID != "nvim" || detected[1].ID != "nano" {
		t.Errorf("expected probe order nvim, nano; got %s, %s", detected[0].ID, detected[1].ID)
	}
}

func TestDetectNoneInstalled(t *testing.T) {
	fakeBinDir(t) // empty dir
	clearEditorEnv(t)

	if detected := Detect(); len(detected) != 0 {
		t.Errorf("expected empty detection, got %v", detected)
	}
}

func TestDetectEnvCandidates(t *testing.T) {
	fakeBinDir(t, "myeditor")
	t.Setenv("VISUAL", "myeditor -w")
	t.Setenv("EDITOR", "")

	detected := Detect()
	var env *Editor
	for i, ed := range detected {
		if ed.ID == EnvVisualID {
			env = &detected[i]
		}
	}
	if env == nil {
		t.Fatal("expected $VISUAL candidate in list")
	}
	// The binary and its args from $VISUAL ("myeditor -w") are preserved.
	if got := env.Command("f.txt"); len(got) != 3 || got[0] != "myeditor" || got[1] != "-w" || got[2] != "f.txt" {
		t.Errorf("expected [myeditor -w f.txt], got %v", got)
	}

	// A $EDITOR pointing at a missing binary must not be offered.
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "definitely-not-installed")
	for _, ed := range Detect() {
		if ed.ID == EnvEditorID {
			t.Errorf("env editor with missing binary should not be offered")
		}
	}
}

func TestEmacsTerminalArgs(t *testing.T) {
	fakeBinDir(t, "emacs")
	clearEditorEnv(t)

	ed, ok := FindEditor("emacs", Detect())
	if !ok {
		t.Fatal("emacs not detected")
	}
	got := ed.Command("/tmp/file.txt")
	want := []string{"emacs", "-nw", "/tmp/file.txt"}
	if len(got) != len(want) {
		t.Fatalf("expected %v, got %v", want, got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("expected %v, got %v", want, got)
		}
	}
}

func TestResolveSavedEditor(t *testing.T) {
	detected := []Editor{{ID: "vim"}, {ID: "nano"}}

	ed, fallback := Resolve("nano", detected)
	if ed.ID != "nano" || fallback {
		t.Errorf("expected nano without fallback, got %s (fallback=%v)", ed.ID, fallback)
	}
}

func TestResolveMissingSavedEditorFallsBack(t *testing.T) {
	detected := []Editor{{ID: "vim"}, {ID: "nano"}}

	ed, fallback := Resolve("gone-editor", detected)
	if !fallback {
		t.Errorf("expected fallback flag when saved editor vanished")
	}
	if ed.ID != "vim" {
		t.Errorf("expected first detected editor vim, got %s", ed.ID)
	}
}

func TestResolveNothingDetected(t *testing.T) {
	ed, fallback := Resolve("vim", nil)
	if ed.ID != "" || fallback {
		t.Errorf("expected empty editor, no fallback; got %s (%v)", ed.ID, fallback)
	}
}
