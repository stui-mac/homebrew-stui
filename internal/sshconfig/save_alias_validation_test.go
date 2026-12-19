package sshconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSaveHostEntryRejectsSpaceAlias(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config")

	entry := HostEntry{Alias: "server loadbalancer", HostName: "10.0.0.1", User: "admin"}
	saved, err := SaveHostEntry(path, entry, "")
	if err == nil {
		t.Fatal("SaveHostEntry with space-containing alias = nil error, want error")
	}
	if saved != nil {
		t.Errorf("saved entry = %+v, want nil on validation failure", saved)
	}

	if _, err := os.Stat(path); err == nil {
		data, _ := os.ReadFile(path)
		t.Errorf("config file was written despite invalid alias:\n%s", data)
	}
}
