package forwardview

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"stui/internal/sshconfig"
)

func newTestModel(rules ...sshconfig.ForwardRule) Model {
	host := sshconfig.HostEntry{Alias: "testhost", Forwards: rules}
	return New(host, true, nil, 80, 24)
}

func key(s string) tea.Msg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func TestToggleOnLoginEmitsSavedMsg(t *testing.T) {
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	m := newTestModel(rule)

	_, cmd := m.Update(key(" "))
	if cmd == nil {
		t.Fatal("expected a command after toggling on-login")
	}
	msg := cmd()
	saved, ok := msg.(SavedMsg)
	if !ok {
		t.Fatalf("got %T, want SavedMsg", msg)
	}
	if len(saved.Host.Forwards) != 1 || !saved.Host.Forwards[0].OnLogin {
		t.Fatalf("forward not marked on-login: %+v", saved.Host.Forwards)
	}
}

func TestDeleteRuleEmitsSavedMsg(t *testing.T) {
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	m := newTestModel(rule)

	_, cmd := m.Update(key("x"))
	if cmd == nil {
		t.Fatal("expected a command after deleting")
	}
	saved, ok := cmd().(SavedMsg)
	if !ok {
		t.Fatalf("got %T, want SavedMsg", cmd())
	}
	if len(saved.Host.Forwards) != 0 {
		t.Fatalf("rules not removed: %+v", saved.Host.Forwards)
	}
}

func TestToggleEstablishEmitsToggleMsg(t *testing.T) {
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	m := newTestModel(rule)

	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected a command after enter")
	}
	toggle, ok := cmd().(ToggleMsg)
	if !ok {
		t.Fatalf("got %T, want ToggleMsg", cmd())
	}
	if !toggle.Enable || toggle.Host != "testhost" || toggle.Rule.ListenPort != 8080 {
		t.Fatalf("unexpected toggle msg: %+v", toggle)
	}

	// After the app marks it active via a context refresh, enter should
	// cancel instead.
	m.SetHost(m.host, true, map[string]bool{rule.Key(): true})
	_, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	toggle = cmd().(ToggleMsg)
	if toggle.Enable {
		t.Fatal("expected cancel toggle for active rule")
	}
}

func TestAddRuleViaForm(t *testing.T) {
	m := newTestModel()

	// Open the add form.
	m, _ = m.Update(key("a"))
	if m.mode != modeForm {
		t.Fatal("expected form mode")
	}

	// Type listen "8080" (tab from the direction toggle moves to Listen).
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	for _, r := range "8080" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	// Move to target and type "localhost:80".
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab})
	for _, r := range "localhost:80" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	// Save.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected save command")
	}
	saved, ok := cmd().(SavedMsg)
	if !ok {
		t.Fatalf("got %T, want SavedMsg", cmd())
	}
	if len(saved.Host.Forwards) != 1 {
		t.Fatalf("rule not added: %+v", saved.Host.Forwards)
	}
	r := saved.Host.Forwards[0]
	if r.ListenPort != 8080 || r.TargetHost != "localhost" || r.TargetPort != 80 || r.Remote {
		t.Fatalf("unexpected rule: %+v", r)
	}
	if m.mode != modeList {
		t.Fatal("expected to return to list mode")
	}
}

func TestFormValidationShowsError(t *testing.T) {
	m := newTestModel()
	m, _ = m.Update(key("a"))
	// Enter with empty fields must not save and must set an error.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("expected no command for invalid form")
	}
	if m.err == "" {
		t.Fatal("expected validation error")
	}
	if m.mode != modeForm {
		t.Fatal("expected to stay in form mode on validation error")
	}
}

func TestCloseMarksViewClosed(t *testing.T) {
	m := newTestModel()
	m, cmd := m.Update(key("q"))
	if cmd != nil {
		t.Fatal("expected no message command on close anymore")
	}
	if !m.IsClosed() {
		t.Fatal("expected model marked closed")
	}
}

func TestSetHostSwitchesContext(t *testing.T) {
	m := newTestModel()

	other := sshconfig.HostEntry{
		Alias: "other",
		Forwards: []sshconfig.ForwardRule{
			{ListenPort: 9999, TargetHost: "example.com", TargetPort: 443},
		},
	}
	m.SetHost(other, false, nil)
	if m.host.Alias != "other" || len(m.rules) != 1 || m.connected {
		t.Fatalf("host context not switched: %+v", m)
	}

	// Same context again must be a no-op (preserves e.g. form state).
	m.mode = modeForm
	m.SetHost(other, false, nil)
	if m.mode != modeForm {
		t.Fatal("unchanged context should not reset the view")
	}
}

func TestFormPlaceholdersAreDirectionAware(t *testing.T) {
	m := newTestModel()
	m, _ = m.Update(key("a")) // open the add-rule form (direction defaults to local)

	if view := m.View(); !strings.Contains(view, "e.g. 8080 or 127.0.0.1:8080") || !strings.Contains(view, "e.g. localhost:80 (your server)") {
		t.Fatalf("local placeholders missing from view:\n%s", view)
	}

	// Toggle the direction field to remote and re-render.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if view := m.View(); !strings.Contains(view, "e.g. 9090 or 0.0.0.0:9090") || !strings.Contains(view, "e.g. localhost:22 (your PC)") {
		t.Fatalf("remote placeholders missing from view:\n%s", view)
	}
}

func TestToggleActiveDotIsOptimistic(t *testing.T) {
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	m := newTestModel(rule)

	// Rule starts inactive: no ● anywhere.
	if strings.Contains(m.View(), "●") {
		t.Fatalf("rule should start inactive")
	}

	// Enter establishes it: the dot flips immediately (before any app ack).
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("enter emitted no command")
	}
	if !strings.Contains(m.View(), "●") {
		t.Fatalf("active dot did not flip optimistically on enter:\n%s", m.View())
	}
	toggle, ok := cmd().(ToggleMsg)
	if !ok || !toggle.Enable || toggle.Rule.Key() != rule.Key() {
		t.Fatalf("unexpected toggle message: %T %+v", cmd(), toggle)
	}

	// A second enter cancels: dot flips back.
	m, cmd = m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if strings.Contains(m.View(), "●") {
		t.Fatalf("active dot did not flip back on second enter:\n%s", m.View())
	}
	toggle, ok = cmd().(ToggleMsg)
	if !ok || toggle.Enable {
		t.Fatalf("unexpected toggle message: %T %+v", cmd(), toggle)
	}
}

// ---------------------------------------------------------------------------
// Dynamic (SOCKS) rules
// ---------------------------------------------------------------------------

func TestDynamicRuleRendersInList(t *testing.T) {
	rule := sshconfig.ForwardRule{Dynamic: true, ListenHost: "127.0.0.1", ListenPort: 1080}
	m := newTestModel(rule)
	v := m.View()
	if !strings.Contains(v, "[D]") {
		t.Errorf("list missing [D] type marker:\n%s", v)
	}
	if !strings.Contains(v, "any") {
		t.Errorf("list missing 'any' target for dynamic rule:\n%s", v)
	}
	if !strings.Contains(v, "1080") {
		t.Errorf("list missing listen port:\n%s", v)
	}
}

func TestDynamicFormHidesTargetAndOnLogin(t *testing.T) {
	m := newTestModel()
	m, _ = m.Update(key("a")) // open add form, direction=local
	// Cycle local -> remote -> dynamic.
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	if m.form[fieldType] != "dynamic" {
		t.Fatalf("expected dynamic type, got %q", m.form[fieldType])
	}
	v := m.View()
	if strings.Contains(v, "Target:") {
		t.Errorf("dynamic form must hide the Target field:\n%s", v)
	}
	if strings.Contains(v, "On login:") {
		t.Errorf("dynamic form must hide the On login field:\n%s", v)
	}
	if !strings.Contains(v, "unauthenticated") {
		t.Errorf("dynamic form missing security hint:\n%s", v)
	}
}

func TestDynamicFormDefaultsPort1080(t *testing.T) {
	m := newTestModel()
	m, _ = m.Update(key("a"))
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	// Leave Listen empty: the dynamic form defaults to 1080 on loopback.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected save command, err=%q", m.err)
	}
	saved, ok := cmd().(SavedMsg)
	if !ok {
		t.Fatalf("got %T, want SavedMsg", cmd())
	}
	r := saved.Host.Forwards[0]
	if !r.Dynamic || r.ListenPort != 1080 || r.ListenHost != "127.0.0.1" {
		t.Fatalf("unexpected dynamic rule: %+v", r)
	}
	if r.OnLogin {
		t.Fatal("dynamic rule must not be on-login")
	}
}

func TestDynamicFormRejectsNonLoopbackBind(t *testing.T) {
	m := newTestModel()
	m, _ = m.Update(key("a"))
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRight})
	m, _ = m.Update(tea.KeyMsg{Type: tea.KeyTab}) // -> Listen
	for _, r := range "0.0.0.0:1080" {
		m, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd != nil {
		t.Fatal("expected no save for non-loopback bind")
	}
	if !strings.Contains(m.err, "loopback") {
		t.Fatalf("expected loopback error, got %q", m.err)
	}
}

func TestCopyProxyEmitsCopyProxyMsg(t *testing.T) {
	rule := sshconfig.ForwardRule{Dynamic: true, ListenHost: "127.0.0.1", ListenPort: 1080}
	m := newTestModel(rule)
	_, cmd := m.Update(key("c"))
	if cmd == nil {
		t.Fatal("expected command on 'c' for dynamic rule")
	}
	msg, ok := cmd().(CopyProxyMsg)
	if !ok {
		t.Fatalf("got %T, want CopyProxyMsg", cmd())
	}
	if msg.Rule.ListenPort != 1080 || msg.Host != "testhost" {
		t.Fatalf("unexpected CopyProxyMsg: %+v", msg)
	}
}

func TestCopyProxyIgnoredForLocalRule(t *testing.T) {
	rule := sshconfig.ForwardRule{ListenPort: 8080, TargetHost: "localhost", TargetPort: 80}
	m := newTestModel(rule)
	_, cmd := m.Update(key("c"))
	if cmd != nil {
		t.Fatal("'c' on a local rule must be a no-op")
	}
}

func TestDynamicRuleEditRoundTrip(t *testing.T) {
	rule := sshconfig.ForwardRule{Dynamic: true, ListenHost: "127.0.0.1", ListenPort: 1081}
	m := newTestModel(rule)
	m, _ = m.Update(key("e")) // edit selected
	if m.form[fieldType] != "dynamic" {
		t.Fatalf("edit form type = %q, want dynamic", m.form[fieldType])
	}
	if m.form[fieldListen] != "127.0.0.1:1081" {
		t.Fatalf("edit form listen = %q", m.form[fieldListen])
	}
	// Saving unchanged must keep the rule dynamic and not invent a target.
	m, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	if cmd == nil {
		t.Fatalf("expected save, err=%q", m.err)
	}
	saved := cmd().(SavedMsg)
	r := saved.Host.Forwards[0]
	if r != rule {
		t.Fatalf("round trip changed rule: %+v", r)
	}
}

func TestRenderWidthCheck(t *testing.T) {
	host := sshconfig.HostEntry{Alias: "testhost", Forwards: []sshconfig.ForwardRule{
		{Dynamic: true, ListenHost: "127.0.0.1", ListenPort: 1080},
	}}
	m := New(host, true, nil, 120, 24)
	v := m.View()
	for _, line := range strings.Split(v, "\n") {
		if w := lipgloss.Width(line); w != 120 {
			t.Errorf("line width %d != 120: %q", w, line)
		}
	}

	// Also with the form open.
	m2, _ := m.Update(key("a"))
	for _, line := range strings.Split(m2.View(), "\n") {
		if w := lipgloss.Width(line); w != 120 {
			t.Errorf("form line width %d != 120: %q", w, line)
		}
	}
}
