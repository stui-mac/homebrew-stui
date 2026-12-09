package shellrunner

import (
	"bytes"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"stui/internal/ssh/master"
)

func TestLaunchCmd_NilCmd(t *testing.T) {
	cmdFunc := LaunchCmd(nil, "testhost")
	msg := cmdFunc()
	finishedMsg, ok := msg.(ShellFinishedMsg)
	if !ok {
		t.Fatalf("expected ShellFinishedMsg, got %T", msg)
	}
	if finishedMsg.Err == nil {
		t.Fatal("expected error for nil exec.Cmd")
	}
	if finishedMsg.Host != "testhost" {
		t.Errorf("expected Host=testhost, got %s", finishedMsg.Host)
	}
}

func TestLaunchShellFromSession_NilSession(t *testing.T) {
	cmdFunc := LaunchShellFromSession(nil, "")
	msg := cmdFunc()
	finishedMsg, ok := msg.(ShellFinishedMsg)
	if !ok {
		t.Fatalf("expected ShellFinishedMsg, got %T", msg)
	}
	if finishedMsg.Err == nil {
		t.Fatal("expected error for nil master session")
	}
}

type testModel struct {
	finishedMsg ShellFinishedMsg
	cmd         *exec.Cmd
	host        string
}

func (m testModel) Init() tea.Cmd {
	return LaunchCmd(m.cmd, m.host)
}

func (m testModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if f, ok := msg.(ShellFinishedMsg); ok {
		m.finishedMsg = f
		return m, tea.Quit
	}
	return m, nil
}

func (m testModel) View() string {
	return ""
}

func TestLaunchCmd_ExecutionSuccess(t *testing.T) {
	tm := testModel{
		cmd:  exec.Command("true"),
		host: "testhost",
	}

	inBuf := bytes.NewReader(nil)
	p := tea.NewProgram(tm, tea.WithInput(inBuf), tea.WithOutput(io.Discard))
	finalModel, err := p.Run()
	if err != nil {
		t.Fatalf("program run error: %v", err)
	}

	result, ok := finalModel.(testModel)
	if !ok {
		t.Fatalf("unexpected model type: %T", finalModel)
	}

	if result.finishedMsg.Err != nil {
		t.Fatalf("unexpected error: %v", result.finishedMsg.Err)
	}
	if result.finishedMsg.Host != "testhost" {
		t.Errorf("expected Host=testhost, got %s", result.finishedMsg.Host)
	}
}

func TestLaunchCmd_ExecutionFailure(t *testing.T) {
	tm := testModel{
		cmd:  exec.Command("false"),
		host: "testhost",
	}

	inBuf := bytes.NewReader(nil)
	p := tea.NewProgram(tm, tea.WithInput(inBuf), tea.WithOutput(io.Discard))
	finalModel, err := p.Run()
	if err != nil {
		t.Fatalf("program run error: %v", err)
	}

	result, ok := finalModel.(testModel)
	if !ok {
		t.Fatalf("unexpected model type: %T", finalModel)
	}

	if result.finishedMsg.Err == nil {
		t.Fatal("expected error from false command")
	}
	if result.finishedMsg.Host != "testhost" {
		t.Errorf("expected Host=testhost, got %s", result.finishedMsg.Host)
	}
}

func TestCheckSocketHealth_SocketNotFound(t *testing.T) {
	err := CheckSocketHealth("", "/tmp/non-existent-socket.sock", "myhost")
	if !errors.Is(err, master.ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
}

func TestCheckSessionHealth_NilSession(t *testing.T) {
	err := CheckSessionHealth(nil, "")
	if !errors.Is(err, master.ErrNotRunning) {
		t.Fatalf("expected ErrNotRunning, got %v", err)
	}
}

func TestHandleShellFinished_Success(t *testing.T) {
	msg := ShellFinishedMsg{
		Host: "myhost",
		Err:  nil,
	}

	cmd := HandleShellFinished(msg, nil, "")
	if cmd != nil {
		t.Fatal("expected nil cmd when ShellFinishedMsg has no error")
	}
}

func TestHandleShellFinished_ErrorWithDeadSocket(t *testing.T) {
	msg := ShellFinishedMsg{
		Host: "myhost",
		Err:  errors.New("connection closed unexpectedly"),
	}

	cmd := HandleShellFinished(msg, nil, "")
	if cmd == nil {
		t.Fatal("expected non-nil cmd when ShellFinishedMsg has error")
	}

	resultMsg := cmd()
	dropMsg, ok := resultMsg.(ShellDropDetectedMsg)
	if !ok {
		t.Fatalf("expected ShellDropDetectedMsg, got %T", resultMsg)
	}
	if dropMsg.Host != "myhost" {
		t.Errorf("expected Host=myhost, got %s", dropMsg.Host)
	}
	if dropMsg.Err == nil {
		t.Error("expected non-nil drop error")
	}
}

func TestCheckSocketHealth_MockSSH(t *testing.T) {
	tmpDir := t.TempDir()
	binDir := filepath.Join(tmpDir, "bin")
	_ = os.MkdirAll(binDir, 0755)

	// Mock socket file
	mockSock := filepath.Join(tmpDir, "test.sock")
	_ = os.WriteFile(mockSock, []byte{}, 0600)

	// Mock SSH script that succeeds on -O check
	mockSSH := filepath.Join(binDir, "ssh")
	script := `#!/bin/sh
if [ "$3" = "-O" ] && [ "$4" = "check" ]; then
    echo "Master running (pid=12345)"
    exit 0
fi
exit 1
`
	_ = os.WriteFile(mockSSH, []byte(script), 0755)

	err := CheckSocketHealth(tmpDir, mockSock, "myhost")
	if err != nil {
		t.Fatalf("expected healthy check, got: %v", err)
	}

	// Mock SSH script that fails on -O check
	failScript := `#!/bin/sh
echo "Control socket connect failed" >&2
exit 255
`
	_ = os.WriteFile(mockSSH, []byte(failScript), 0755)

	err = CheckSocketHealth(tmpDir, mockSock, "myhost")
	if err == nil {
		t.Fatal("expected health check failure, got nil")
	}
}
