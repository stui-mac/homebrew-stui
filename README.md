# stui

**stui** is a custom terminal SSH/SFTP client written in Go. It provides a fast, keyboard-driven TUI (terminal user interface) for managing SSH hosts, keys, and file transfers — built on the [Charm](https://charm.sh) ecosystem ([Bubble Tea](https://github.com/charmbracelet/bubbletea), [Lip Gloss](https://github.com/charmbracelet/lipgloss), [Bubbles](https://github.com/charmbracelet/bubbles)).

A defining feature: stui ships with its own **isolated, statically compiled OpenSSH bundle** (OpenSSH + OpenSSL + libfido2 + libcbor + zlib), giving it first-class **FIDO2/YubiKey** security-key support without touching or shadowing your system's SSH installation.

## Features

- **Host management from `~/.ssh/config`** — parses, validates, and lints your SSH config; browse hosts with fuzzy-style filtering.
- **Reliable multiplexed connections** — each stui instance maintains one OpenSSH `ControlMaster` connection over a per-user control socket (`/tmp/stui-<uid>/`), which both the shell and the SFTP session share for fast, resilient reconnects.
- **Full-screen shell handoff** — interactive shells take over the terminal directly (`tea.ExecProcess`), so `vim`, `tmux`, `htop`, and other TUI apps work natively with zero emulation overhead.
- **Integrated SFTP browser** — dual-pane file transfer manager (list, upload, download, navigate), sharing the same multiplexed connection as your shell.
- **Key management** — generate keys, view/copy public keys, import keys from your Yubikey, assign keys to hosts, and delete keys, all from the UI.
- **Hardware security keys** — FIDO2/YubiKey support via the bundled `ssh-sk-helper`, including a key-import dialog.
- **Isolated OpenSSH bundle** — `ssh`, `ssh-keygen`, `ssh-add`, `ssh-agent`, `sftp`, and `ssh-sk-helper` live under `build/openssh/` (or Homebrew's `libexec`) and are never added to your `PATH`.

## Requirements

- macOS (arm64 only)
- Go 1.27+ (for building from source)
- To build the OpenSSH bundle: `cc`, `cmake`, `pkg-config`, `perl`, `git`, and Xcode command-line tools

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

# 1. Build the isolated OpenSSH bundle (first run downloads sources into build/src)
./build-stui.sh

# 2. Build stui itself
go build -o stui ./cmd/stui
```

The binary expects the OpenSSH bundle at `./build/openssh/` relative to its working directory; when installed via Homebrew, the bundle is resolved relative to the executable (`../libexec/openssh`).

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
  app/               Top-level application model and view routing
  bundle/            Discovery/validation of the OpenSSH bundle binaries
  ssh/
    master/          ControlMaster session lifecycle and multiplexing
    shell/           Shell command construction (full-screen handoff)
    socket/          Control-socket path management (macOS length limits, liveness)
  sshconfig/         ~/.ssh/config parsing, validation, and linting
  sshkey/            Key generation, listing, and inspection
  auth/
    memzero/         Secure zeroing of sensitive buffers
    pty/             PTY allocation and ANSI output handling
  sftp/
    client/          SFTP client wrapper
    transfer/        Concurrent upload/download transfer manager
  ui/
    hostlist/        Host & key list views and dialogs
    sessionhub/      Connection status dashboard (shell / sftp / disconnect)
    shellrunner/     Embedded terminal + process handoff
    sftpview/        SFTP browser UI
    connecting/      Connection status screen
    helpfooter/      Context-sensitive keybinding footer
    theme/           Styling
build-stui.sh        Builds the static OpenSSH bundle (versions pinned in versions.env)
scripts/             Release packaging, signing/notarization, version bumping
Formula/stui.rb      Homebrew formula
```

## Building the OpenSSH Bundle

`build-stui.sh` clones and statically compiles the pinned dependency versions from [`versions.env`](versions.env) (OpenSSH, OpenSSL, libcbor, libfido2, zlib) into `build/openssh/`. Re-runs are incremental — sources are only re-fetched when a pinned tag changes. Required binaries (`ssh`, `ssh-keygen`, `ssh-add`, `ssh-agent`, `sftp`) and helpers (`ssh-sk-helper`, `sftp-server`) are validated at startup by `internal/bundle`.

## Releasing

```sh
./scripts/package-release.sh    # builds tarball + sha256 into dist/
./scripts/sign-and-notarize.sh  # macOS code signing & notarization
./scripts/update-versions.sh    # bump versions across formula/docs
```

## License

Apache License 2.0 — see [LICENSE](LICENSE). Third-party licenses for the bundled OpenSSH, OpenSSL, libfido2, libcbor, and zlib are shipped alongside the bundle under `share/licenses/`.