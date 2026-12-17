package app

import (
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func tmuxBarSegmentCenter(t *testing.T, m *AppModel, sess *ServerSession, i int) int {
	t.Helper()
	segments := m.tmuxBarSegments(sess)
	if i >= len(segments) {
		t.Fatalf("segment index %d out of range (have %d segments)", i, len(segments))
	}
	offset := 0
	for j := 0; j < i; j++ {
		offset += lipgloss.Width(segments[j])
	}
	// Aim at the label itself, well inside the padded button.
	return offset + lipgloss.Width(segments[i])/2
}

func TestTmuxBarSessionAt_HitsEachSessionCenter(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	sess := &ServerSession{
		TmuxSessions: []string{"main", "work", "scratch"},
		TmuxCurrent:  "work",
	}

	for i, want := range []string{"main", "work", "scratch"} {
		x := tmuxBarSegmentCenter(t, app, sess, i)
		got, ok := app.tmuxBarSessionAt(sess, x)
		if !ok {
			t.Errorf("session %q: click at x=%d missed all buttons", want, x)
			continue
		}
		if got != want {
			t.Errorf("session %q: click at x=%d hit %q", want, x, got)
		}
	}
}

func TestTmuxBarSessionAt_MissesMarginsAndPastEnd(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	sess := &ServerSession{
		TmuxSessions: []string{"main", "work"},
		TmuxCurrent:  "main",
	}

	segments := app.tmuxBarSegments(sess)
	end := 0
	for _, seg := range segments {
		end += lipgloss.Width(seg)
	}
	if _, ok := app.tmuxBarSessionAt(sess, end+5); ok {
		t.Errorf("click past the last button should miss, hit something")
	}
	// The 1-column right margin between buttons belongs to no session.
	if _, ok := app.tmuxBarSessionAt(sess, lipgloss.Width(segments[0])-1); ok {
		t.Errorf("click on a button's right margin should miss, hit something")
	}
}

func TestTmuxBarSessionAt_FallsBackToCurrentSession(t *testing.T) {
	app, err := New(AppConfig{ConfigPath: "/nonexistent-config"})
	if err != nil {
		t.Fatalf("failed to create AppModel: %v", err)
	}
	t.Cleanup(func() { _ = app.Shutdown() })

	// List not loaded yet: only the attached session is shown.
	sess := &ServerSession{TmuxCurrent: "solo"}
	x := tmuxBarSegmentCenter(t, app, sess, 0)
	got, ok := app.tmuxBarSessionAt(sess, x)
	if !ok || got != "solo" {
		t.Errorf("expected click to hit the attached session %q, got %q (ok=%v)", "solo", got, ok)
	}
}
