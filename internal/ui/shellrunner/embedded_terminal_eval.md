# Technical Evaluation: Embedded Terminal Panes vs. Process Handoff

## 1. Executive Summary

This document evaluates approaches for running interactive terminal sessions in **stui**:
1. **Full-Screen Process Handoff (`tea.ExecProcess`)**: Temporarily yielding terminal control directly to OpenSSH.
2. **Embedded Terminal Emulation (`creack/pty` + `vt10x`)**: Hosting interactive terminal sessions inside split-pane TUI widgets.

## 2. Approach Comparison

| Capability / Metric | Full-Screen Handoff (`tea.ExecProcess`) | Embedded Terminal Widget (`pty` + `vt10x`) |
|---|---|---|
| **Invocation Model** | OpenSSH child process directly attached to standard terminal I/O streams | Child process attached to PTY slave; Go read loop feeds virtual terminal state machine |
| **Terminal Compatibility** | 100% native (truecolor, OSC 52 clipboard, mouse tracking, Sixel/Kitty graphics) | Limited to features supported by the Go VT100/VT220 emulator library |
| **Signal Handling** | Native OS signals (`SIGWINCH`, `SIGINT`, `SIGTSTP`) handled directly by OpenSSH/host | Must intercept TUI window resize and propagate `ioctl(TIOCSWINSZ)` to PTY master |
| **Performance / Overhead** | Zero Go overhead; direct kernel I/O throughput | CPU & memory overhead parsing escape sequences and re-rendering Bubble Tea frame buffers |
| **Layout Flexibility** | Full-screen only (yields alternate screen buffer temporarily) | Supports split-screen layouts, side-by-side SFTP/Shell, floating panes |
| **Crash & Drop Resilience** | High: terminal state cleanly restored upon process exit | Medium: requires active cleanup of PTY file descriptors and background goroutines |

## 3. Detailed Architecture Analysis

### 3.1 Full-Screen Process Handoff (Primary Strategy)
- **Mechanism**: Invoked via `tea.ExecProcess(BuildShellCmd(...), callback)`.
- **Workflow**:
  1. Bubble Tea exits alternate screen buffer and disables raw terminal mode.
  2. OpenSSH subprocess takes direct ownership of `/dev/tty` and OS signals.
  3. User interacts with remote shell (e.g. `vim`, `htop`, `tmux`) with native speed and zero emulation artifacts.
  4. On process exit (or connection loss), Bubble Tea re-enters alternate screen mode and recalculates view layout.
- **Benefits**: Maximizes reliability, user responsiveness, and eliminates emulation discrepancies.

### 3.2 Embedded Terminal Emulation (Split-Screen / Future Extension)
- **Mechanism**:
  1. Allocate pseudo-terminal pair via `github.com/creack/pty`.
  2. Spawn OpenSSH process attached to slave PTY.
  3. Stream stdout from master PTY into virtual terminal emulator (e.g. `github.com/hinshun/vt10x`).
  4. Render the 2D character matrix into a Bubble Tea viewport / Lip Gloss panel.
- **Considerations**:
  - High-throughput terminal output (e.g., `cat` on a large file) requires rate-limiting frame rendering to prevent UI stutter.
  - Keyboard focus switching between TUI navigation and PTY input capture must be explicitly managed.

## 4. Conclusion & Recommendation

For **Subtask 05 (Shell Integration)**, `tea.ExecProcess` is the primary and recommended implementation strategy:
- Delivers the fastest, most reliable user experience without authentication overhead.
- Maintains strict compatibility with all complex terminal tools (`vim`, `tmux`, `htop`).
- Avoids unnecessary memory and CPU overhead.
