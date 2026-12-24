package helpfooter

import (
	"reflect"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/key"
)

// TestOrderedHelpFactory checks the factory itself: whatever order the
// bindings are supplied in, orderedHelp returns them in the canonical
// section order (actions → navigation → back/close → quit → help), with
// stable relative order inside each section.
func TestOrderedHelpFactory(t *testing.T) {
	k := DefaultKeyMap()
	shuffled := []key.Binding{
		k.Help,
		k.NextAction,
		k.AddHost,
		k.Quit,
		k.BackToList,
		k.SwitchTab,
	}
	got := k.orderedHelp(shuffled)
	var labels []string
	for _, b := range got {
		labels = append(labels, b.Help().Desc)
	}
	// navigate and switch tab are both navigation: the stable sort keeps
	// their input order (navigate was supplied first).
	want := []string{"add host", "navigate", "switch tab", "back to host list", "quit", "toggle help"}
	if strings.Join(labels, "|") != strings.Join(want, "|") {
		t.Fatalf("factory order mismatch:\n got: %v\nwant: %v", labels, want)
	}

	// The factory must not mutate the caller's slice.
	if !reflect.DeepEqual(shuffled[0], k.Help) {
		t.Error("orderedHelp mutated the input slice")
	}
}

// TestFooterOrderConsistentAcrossTabs renders the short footer of several
// tabs and asserts the same section order everywhere: action bindings come
// first, then navigation, then back/close, then quit, with the help toggle
// always last. This is what previously drifted between tab 1 and tab 3.
func TestFooterOrderConsistentAcrossTabs(t *testing.T) {
	idx := func(haystack, needle string) int { return strings.Index(haystack, needle) }
	requireAfter := func(t *testing.T, view, first, second string) {
		t.Helper()
		i1, i2 := idx(view, first), idx(view, second)
		if i1 < 0 || i2 < 0 {
			t.Fatalf("footer missing %q or %q, view is:\n%s", first, second, view)
		}
		if i1 > i2 {
			t.Errorf("expected %q before %q, view is:\n%s", first, second, view)
		}
	}

	m := New(200)

	// Tab 1: Hosts.
	m.SetState(ScreenHostList)
	v := m.View()
	requireAfter(t, v, "connect", "switch tab")  // actions before nav
	requireAfter(t, v, "switch tab", "quit")     // nav before quit
	requireAfter(t, v, "quit", "toggle help")    // quit before help
	requireAfter(t, v, "add host", "switch tab") // actions before nav

	// Tab 2: Keys.
	m.SetState(ScreenKeyList)
	v = m.View()
	requireAfter(t, v, "gen key", "switch tab")
	requireAfter(t, v, "switch tab", "quit")
	requireAfter(t, v, "quit", "toggle help")

	// Tab 3: Session hub (master connection info).
	m.SetState(ScreenSessionHub)
	v = m.View()
	requireAfter(t, v, "disconnect", "navigate")           // actions before nav
	requireAfter(t, v, "navigate", "back to host list")    // nav before back
	requireAfter(t, v, "back to host list", "toggle help") // back before help

	// Port Forwards tab: actions, then nav, then back.
	m.SetState(ScreenForwards)
	v = m.View()
	requireAfter(t, v, "establish/cancel", "switch tab")
	requireAfter(t, v, "switch tab", "back to hosts")

	// SFTP tab: pane navigation (the section leader), then actions, then
	// close/back last.
	m.SetState(ScreenSFTP)
	v = m.View()
	requireAfter(t, v, "switch pane", "upload")
	requireAfter(t, v, "upload", "back")
}
