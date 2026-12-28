package hostlist

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestHostsTabShowsConfigPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available")
	}
	cfgPath := filepath.Join(home, ".ssh", "config")

	m := New(sampleHosts(), cfgPath, 100, 30)

	view := m.View()
	if !strings.Contains(view, "SSH config:") {
		t.Fatalf("expected config path label in hosts view, got:\n%s", view)
	}
	if !strings.Contains(view, "~/.ssh/config") {
		t.Errorf("expected tilde-collapsed path in hosts view, got:\n%s", view)
	}

	// Other tabs should not carry the banner.
	m.SetActiveTab(TabKeys)
	if strings.Contains(m.View(), "SSH config:") {
		t.Errorf("config path banner should only render on the hosts tab")
	}
}

func TestHostsTabHidesEmptyConfigPath(t *testing.T) {
	m := New(sampleHosts(), "", 100, 30)
	if strings.Contains(m.View(), "SSH config:") {
		t.Errorf("expected no config path line when path is empty")
	}
}
