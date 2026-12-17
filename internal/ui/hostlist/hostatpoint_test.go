package hostlist

import (
	"testing"

	"github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/sshconfig"
)

func probeHosts(n int) []sshconfig.HostEntry {
	hosts := make([]sshconfig.HostEntry, n)
	for i := range hosts {
		hosts[i] = sshconfig.HostEntry{
			Alias:    string(rune('a' + i)),
			HostName: "10.0.0.1",
			User:     "u",
			Port:     22,
		}
	}
	return hosts
}

func TestHostAtPoint_HitsEachHostRow(t *testing.T) {
	hosts := probeHosts(5)
	m := New(hosts, "/tmp/config", 80, 20)

	// Layout inside the hostlist view: 1 empty title line + 2 status-bar
	// lines, then two-line item blocks.
	const chrome = 3
	for i := range hosts {
		for _, offset := range []int{0, 1} {
			y := chrome + i*2 + offset
			got, ok := m.HostAtPoint(y)
			if !ok {
				t.Errorf("HostAtPoint(%d): miss on host %q row line %d", y, hosts[i].Alias, offset)
				continue
			}
			if got.Alias != hosts[i].Alias {
				t.Errorf("HostAtPoint(%d): got %q, want %q", y, got.Alias, hosts[i].Alias)
			}
		}
	}
}

func TestHostAtPoint_MissesChromeAndEmptySpace(t *testing.T) {
	hosts := probeHosts(3)
	m := New(hosts, "/tmp/config", 80, 20)

	// Title line, status bar lines, and trailing empty space.
	for _, y := range []int{-1, 0, 1, 2, 9, 19, 100} {
		if _, ok := m.HostAtPoint(y); ok {
			t.Errorf("HostAtPoint(%d): expected miss on chrome/empty space", y)
		}
	}
}

func TestHostAtPoint_FilteringShiftsChrome(t *testing.T) {
	hosts := probeHosts(3)
	m := New(hosts, "/tmp/config", 80, 20)

	filtering, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("/")})
	if filtering.hostList.FilterState() != list.Filtering {
		t.Fatalf("expected filter prompt to be active")
	}

	// Filter prompt (2 lines incl. padding) + status bar (2 lines).
	const chrome = 4
	got, ok := filtering.HostAtPoint(chrome)
	if !ok {
		t.Fatalf("HostAtPoint(%d) while filtering: miss on first host row", chrome)
	}
	if got.Alias != hosts[0].Alias {
		t.Errorf("HostAtPoint(%d) while filtering: got %q, want %q", chrome, got.Alias, hosts[0].Alias)
	}
	if _, ok := filtering.HostAtPoint(chrome - 1); ok {
		t.Errorf("HostAtPoint(%d) while filtering: expected miss on chrome", chrome-1)
	}
}

func TestHostAtPoint_WarningBannerShiftsRows(t *testing.T) {
	hosts := probeHosts(3)
	m := New(hosts, "/tmp/config", 80, 20)
	m.SetWarnings([]sshconfig.ValidationWarning{{Directive: "Match"}})

	const chrome = 3 + 1 // banner adds one line
	got, ok := m.HostAtPoint(chrome)
	if !ok {
		t.Fatalf("HostAtPoint(%d) with banner: miss on first host row", chrome)
	}
	if got.Alias != hosts[0].Alias {
		t.Errorf("HostAtPoint(%d) with banner: got %q, want %q", chrome, got.Alias, hosts[0].Alias)
	}
}

func TestHostAtPoint_PaginationPageOffset(t *testing.T) {
	hosts := probeHosts(20)
	// Small viewport so several pages exist.
	m := New(hosts, "/tmp/config", 80, 10)
	if m.hostList.Paginator.TotalPages < 2 {
		t.Fatalf("expected multiple pages, got %d", m.hostList.Paginator.TotalPages)
	}
	// Advance to page 2 so the page start offset is non-zero.
	m.hostList.Paginator.NextPage()

	const chrome = 3
	got, ok := m.HostAtPoint(chrome)
	if !ok {
		t.Fatalf("HostAtPoint(%d) on page 2: miss on first visible row", chrome)
	}
	per := m.hostList.Paginator.PerPage
	if got.Alias != hosts[per].Alias {
		t.Errorf("HostAtPoint(%d) on page 2: got %q, want %q", chrome, got.Alias, hosts[per].Alias)
	}
}

func TestHostAtPoint_KeysTabAndDialogIgnoreClicks(t *testing.T) {
	hosts := probeHosts(3)
	m := New(hosts, "/tmp/config", 80, 20)

	m.SetActiveTab(TabKeys)
	if _, ok := m.HostAtPoint(3); ok {
		t.Errorf("HostAtPoint on Keys tab: expected miss")
	}
	m.SetActiveTab(TabHosts)

	withDialog, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("a")})
	if !withDialog.IsDialogOpen() {
		t.Fatalf("expected host dialog to open")
	}
	if _, ok := withDialog.HostAtPoint(3); ok {
		t.Errorf("HostAtPoint with dialog open: expected miss")
	}
}
