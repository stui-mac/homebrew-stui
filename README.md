# stui

**stui** is a custom terminal SSH/SFTP client written in Go. It provides a fast, keyboard-driven TUI (terminal user interface) for managing SSH hosts, keys, and file transfers — built on the [Charm](https://charm.sh) ecosystem ([Bubble Tea](https://github.com/charmbracelet/bubbletea), [Lip Gloss](https://github.com/charmbracelet/lipgloss), [Bubbles](https://github.com/charmbracelet/bubbles)).

stui drives a standard OpenSSH client — via the Homebrew [`openssh`](https://formulae.brew.sh/formula/openssh) dependency when installed with Homebrew, or any OpenSSH on your `PATH` — and locates its `ssh-sk-helper` automatically, giving it first-class **FIDO2/YubiKey** security-key support without touching or shadowing your system's SSH installation.

## Features

- **Host management from `~/.ssh/config`** — parses, validates, and lints your SSH config; browse hosts with fuzzy-style filtering.
- **Reliable multiplexed connections** — each stui instance maintains one OpenSSH `ControlMaster` connection over a per-user control socket (`/tmp/stui-<uid>/`), which both the shell and the SFTP session share for fast, resilient reconnects.
- **Full-screen shell handoff** — interactive shells take over the terminal directly (`tea.ExecProcess`), so `vim`, `tmux`, `htop`, and other TUI apps work natively with zero emulation overhead.
- **Integrated SFTP browser** — dual-pane file transfer manager (list, upload, download, navigate), sharing the same multiplexed connection as your shell.
- **Port forwarding** — per-host local (`-L`) and remote (`-R`) forwarding rules with an optional *on login* flag: on-login rules ride the master connection, the rest can be established or cancelled at runtime from the Port Forwards tab.
- **Key management** — generate keys, view/copy public keys, import keys from your Yubikey, assign keys to hosts, and delete keys, all from the UI.
- **Hardware security keys** — FIDO2/YubiKey support via OpenSSH's `ssh-sk-helper`, including a key-import dialog.
- **OpenSSH discovery** — uses Homebrew's keg-only `openssh` when available, then falls back to the system OpenSSH; nothing is added to your `PATH`.

## Requirements

- macOS (arm64 only)
- OpenSSH client (`brew install openssh`, or the system `/usr/bin/ssh`)
- Go 1.27+ (for building from source)

## Installation

### Via Homebrew (recommended)

```sh
brew tap mac-stui/stui
brew install stui
```

### From source

```sh
git clone https://github.com/<your-username>/stui.git
cd stui
go build -o stui ./cmd/stui
```

At runtime stui resolves OpenSSH automatically: Homebrew's keg-only `openssh` prefix (including its `ssh-sk-helper`), the system OpenSSH in `/usr/bin`, or `ssh` on your `PATH`. Set `STUI_HOME` to point at a custom bundle if you prefer to pin your own.

## Usage

```
stui [flags] [host]
```

| Flag | Description |
|------|-------------|
| `-version`, `-v` | Print version information and exit |
| `-debug`, `-d` | Enable debug logging to `stui-debug.log` |

Provide an optional host alias (as defined in `~/.ssh/config`) to connect immediately on launch; otherwise you start at the interactive host list.

The UI is fully keyboard-driven — a help footer at the bottom of every screen shows the available bindings (switch tabs, create/edit/delete hosts, generate or import keys, connect, quit, and more).

## Project Structure

```
cmd/stui/            Entry point: flags, logging, signal handling, Bubble Tea bootstrap
internal/
  app/               Top-level application model, state machine, and view routing
  bundle/            Discovery/validation of OpenSSH binaries (bundled or system)
  ssh/
    master/          ControlMaster session lifecycle, multiplexing, and liveness watcher
    shell/           Shell command construction (full-screen handoff, tmux integration)
    socket/          Control-socket path management (macOS length limits, liveness)
  sshconfig/         ~/.ssh/config parsing, validation, alias saving, and linting
  sshkey/            Key generation, listing, and inspection
  auth/
    memzero/         Secure zeroing of sensitive buffers
    pty/             PTY allocation, output scanning, and ANSI handling
  sftp/
    client/          SFTP client wrapper
    transfer/        Concurrent upload/download transfer manager
  ui/
    hostlist/        Host & key list views and dialogs (host form, key gen/import, delete)
    sessionhub/      Connection status dashboard (shell / sftp / disconnect)
    shellrunner/     Embedded terminal + process handoff, OSC 52 clipboard, tmux mode
    sftpview/        SFTP browser UI with transfer queue dialog
    connecting/      Connection status screen
    helpfooter/      Context-sensitive keybinding footer
    theme/           Styling
scripts/             Release packaging
Formula/stui.rb      Homebrew formula
```

## Releasing

```sh
./scripts/package-release.sh    # builds tarball + sha256 into dist/
```

## License

Apache License 2.0 — see [LICENSE](LICENSE).