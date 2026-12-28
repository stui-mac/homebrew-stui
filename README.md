# stui

**stui** is a custom terminal SSH/SFTP client written in Go. It provides a fast, keyboard-driven TUI (terminal user interface) for managing SSH hosts, keys, and file transfers — built on the [Charm](https://charm.sh) ecosystem ([Bubble Tea](https://github.com/charmbracelet/bubbletea), [Lip Gloss](https://github.com/charmbracelet/lipgloss), [Bubbles](https://github.com/charmbracelet/bubbles)).

stui drives a standard OpenSSH client — via the Homebrew [`openssh`](https://formulae.brew.sh/formula/openssh) dependency when installed with Homebrew, or any OpenSSH on your `PATH` — and locates its `ssh-sk-helper` automatically, giving it first-class **FIDO2/YubiKey** security-key support without touching or shadowing your system's SSH installation.

## Acknowledgements

[LJMunt](https://github.com/LJMunt) for testing the software, giving feedback and providing screenshots.

## Features

- **Host management from `~/.ssh/config`** — parses, validates, and lints your SSH config; browse hosts with fuzzy-style filtering.
- **Reliable multiplexed connections** — each stui instance maintains one OpenSSH `ControlMaster` connection over a per-user control socket (`/tmp/stui-<uid>/`), which both the shell and the SFTP session share for fast, resilient reconnects.
- **Full-screen shell handoff** — interactive shells take over the terminal directly (`tea.ExecProcess`), so `vim`, `tmux`, `htop`, and other TUI apps work natively with zero emulation overhead.
- **Integrated SFTP browser** — dual-pane file manager sharing the multiplexed connection: upload, download, mkdir, rename, delete, chmod/chown, plus in-pane **copy** (`c`) and **move** (`v`) with recursive directory support and overwrite confirmation, and **remote editing** (`e`) that downloads a file to your terminal editor of choice and uploads it back automatically when changed.
- **Port forwarding** — per-host local (`-L`), remote (`-R`), and dynamic SOCKS proxy (`-D`) forwarding rules with an optional *on login* flag: on-login rules ride the master connection, the rest can be established or cancelled at runtime from the Port Forwards tab.
- **Auto reconnect** — a supervisor watches the master connection and reconnects automatically when it drops; on revival stui restores on-login and runtime forwards, re-opens SFTP, and runs the host's `StuiRestore` command.
- **Known-host awareness** — hosts are classified as known/new/changed before connecting: first connects go through an in-TUI fingerprint dialog, changed keys are surfaced with a recovery path, and known-host entries can be managed from the host list (`k`). Advisory by default — OpenSSH's own `StrictHostKeyChecking` still enforces.
- **Secret hygiene** — debug logs pass through a redaction writer (no passphrases, key material, or tokens ever hit disk), and sensitive clipboard copies auto-clear after a TTL.
- **Persistent preferences** — your SFTP editor choice and custom SSH config file are remembered in `<configdir>/stui/settings.json` (JSON, human-inspectable) and can be set or overwritten up front with the `-editor` / `-e` and `-config` / `-c` flags.
- **Key management** — generate keys, view/copy public keys, import keys from your Yubikey, assign keys to hosts, and delete keys, all from the UI.
- **Hardware security keys** — FIDO2/YubiKey support via OpenSSH's `ssh-sk-helper`, including a key-import dialog.
- **OpenSSH discovery** — uses Homebrew's keg-only `openssh` when available, then falls back to the system OpenSSH; nothing is added to your `PATH`.

## Screenshots

![List of host configurations](/img/hostconfig.png)

![Master connection view of a host](/img/masterconnection.png)

![SFTP view](/img/sftp.png)

## Requirements

- macOS (arm64) or Linux (RPM packages for `x86_64` / `aarch64`)
- OpenSSH client (`brew install openssh` on macOS; the RPM pulls in `openssh-clients` on Linux)
- Go 1.27+ (for building from source)

## Installation

### Via Homebrew (recommended)

```sh
brew tap mac-stui/stui
brew install stui
```

### Linux via RPM (Fedora, RHEL, AlmaLinux, Rocky, openSUSE, ...)

**Option 1 — dnf repository (recommended, gets updates automatically):**

```sh
sudo curl -o /etc/yum.repos.d/stui.repo \
  https://stui-mac.github.io/homebrew-stui/stui.repo
sudo dnf install stui          # later: sudo dnf upgrade stui
```

**Option 2 — download the RPM directly from the [Releases page](https://github.com/stui-mac/homebrew-stui/releases):**

```sh
# pick your arch: x86_64 (Intel/AMD) or aarch64 (ARM)
ARCH=$(uname -m)
VER=$(curl -s https://api.github.com/repos/stui-mac/homebrew-stui/releases/latest \
        | grep '"tag_name"' | cut -d'"' -f4)   # e.g. v0.4.2

curl -LO "https://github.com/stui-mac/homebrew-stui/releases/download/${VER}/stui-${VER#v}-1.${ARCH}.rpm"
sudo dnf install "./stui-${VER#v}-1.${ARCH}.rpm"
```

Every release also publishes `.sha256` checksums next to each RPM if you want to verify the download.

The package declares `openssh-clients` as a dependency, so a system OpenSSH (with `ssh-sk-helper` for FIDO2/YubiKey support) comes along automatically.

### Linux via APT (Debian, Ubuntu, ...)

**Option 1 — apt repository (recommended, gets updates automatically):**

```sh
sudo install -d /etc/apt/keyrings
curl -fsSL https://stui-mac.github.io/homebrew-stui/stui-archive-keyring.asc \
  | sudo gpg --dearmor -o /etc/apt/keyrings/stui.gpg
echo "deb [signed-by=/etc/apt/keyrings/stui.gpg] https://stui-mac.github.io/homebrew-stui/ stable main" \
  | sudo tee /etc/apt/sources.list.d/stui.list
sudo apt update
sudo apt install stui        # later: sudo apt upgrade stui
```

*(If the repository hasn't been signed yet, add `trusted=yes` to the
`deb` line instead of `signed-by=...` and skip the keyring step.)*

**Option 2 — download the `.deb` directly from the [Releases page](https://github.com/stui-mac/homebrew-stui/releases):**

```sh
# pick your arch: amd64 (Intel/AMD) or arm64 (ARM)
ARCH=$(dpkg --print-architecture)
VER=$(curl -s https://api.github.com/repos/stui-mac/homebrew-stui/releases/latest \
        | grep '"tag_name"' | cut -d'"' -f4)   # e.g. v0.4.2

curl -LO "https://github.com/stui-mac/homebrew-stui/releases/download/${VER}/stui_${VER#v}_${ARCH}.deb"
sudo apt install "./stui_${VER#v}_${ARCH}.deb"
```

Every release also publishes `.sha256` checksums next to each package.

The package declares `openssh-client` as a dependency, so a system OpenSSH (with `ssh-sk-helper` for FIDO2/YubiKey support) comes along automatically.

### From source

```sh
git clone https://github.com/stui-mac/homebrew-stui.git
cd homebrew-stui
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
| `-editor`, `-e` | Set or overwrite the SFTP editor preference (e.g. `nvim`, `vim`, `nano`); persisted immediately |
| `-config`, `-c` | Set or overwrite the SSH config file stui uses (e.g. `~/.ssh/config`); persisted immediately |

Provide an optional host alias (as defined in `~/.ssh/config`) to connect immediately on launch; otherwise you start at the interactive host list.

```sh
stui -e nvim                 # remember nvim as the SFTP editor, then start normally
stui -editor nano myhost     # overwrite the editor preference and connect to myhost
stui -c ~/.ssh/config         # use a custom SSH config file, remembered on every launch
```

Settings live in `<configdir>/stui/settings.json` (override the location with
`STUI_SETTINGS`, mirroring the `STUI_HOME` convention). On the first remote
edit (`e` in the SFTP browser) stui offers a picker listing only the editors
actually found on your `PATH` (`vim`, `nvim`, `nano`, `emacs -nw`, `vi`, plus
`$VISUAL`/`$EDITOR` as custom candidates); the choice is saved and reused on
later edits. If a saved editor disappears from `PATH`, stui falls back to the
first editor it finds and tells you.

The UI is fully keyboard-driven — a help footer at the bottom of every screen shows the available bindings (switch tabs, create/edit/delete hosts, generate or import keys, connect, quit, and more).

## Project Structure

```
cmd/stui/            Entry point: flags, logging, signal handling, Bubble Tea bootstrap
internal/
  app/               Top-level application model, state machine, view routing, runtime port-forward actions,
                     auto-reconnect revival, and known-host key dialogs
  bundle/            Discovery/validation of OpenSSH binaries (bundled or system)
  clipboard/         Clipboard writes with secret-hygiene rules (OSC 52 + native, auto-clear TTL)
  logredact/         Redaction writer keeping secrets out of debug logs
  prefs/             Persistent user settings (<configdir>/stui/settings.json) and editor discovery
  knownhosts/        known_hosts parsing, mutation, and extra-hosts support
  ssh/
    forward/         Runtime port-forward lifecycle (local -L, remote -R, dynamic SOCKS -D)
    master/          ControlMaster session lifecycle, multiplexing, liveness watcher, and reconnect supervisor
    shell/           Shell command construction (full-screen handoff, tmux integration)
    socket/          Control-socket path management (macOS length limits, liveness)
  sshconfig/         ~/.ssh/config parsing, validation, alias saving, forward rules, and linting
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
    forwardview/     Port Forwards tab (list, add, and cancel -L/-R/-D rules at runtime)
    shellrunner/     Embedded terminal + process handoff, OSC 52 clipboard, tmux mode
    sftpview/        SFTP browser UI: transfer queue, copy/move, and remote-edit flow
    connecting/      Connection status screen
    helpfooter/      Context-sensitive keybinding footer
    theme/           Styling
scripts/             Release packaging (tarball + RPM + DEB)
packaging/rpm/       RPM spec
Formula/stui.rb      Homebrew formula
```

## Releasing

Pushing a `v*` tag runs `.github/workflows/release.yml`, which builds the
tarballs on GitHub Actions, packages RPMs (`x86_64` + `aarch64`) and DEBs
(`amd64` + `arm64`), attaches everything (with SHA-256 checksums) to the
GitHub Release, updates the Homebrew formula, and publishes the dnf/yum +
APT repositories to GitHub Pages.

### Homebrew formula (main distribution channel, fully automatic)

This repository doubles as the Homebrew tap (`homebrew-stui` under
`stui-mac` → `brew tap stui-mac/stui`). On every tag the release workflow:

1. builds the per-platform tarballs (macOS arm64, Linux amd64/arm64),
2. computes their SHA-256 checksums,
3. patches `Formula/stui.rb` — bumping `version` and rewriting each
   platform's `url` + `sha256` to point at the new release assets,
4. commits and pushes the updated formula to `main` as `stui vX.Y.Z`.

No manual formula work is needed — once the workflow finishes, existing
users pick up the new version with `brew upgrade stui`. The macOS binary
is installed as a prebuilt (ad-hoc signed) bottle-style tarball; the
`head` build recipe compiles from source with Go if anyone needs it.

### RPM and DEB (GitHub Release + hosted repositories)

The same tag run packages Linux binaries from the release tarballs:

- **RPM** (`x86_64` + `aarch64`, fedora/RHEL family) and **DEB**
  (`amd64` + `arm64`, debian/ubuntu family) are built natively on GitHub
  runners and attached to the GitHub Release together with `.sha256`
  checksums. Both declare their OpenSSH dependency, so
  `ssh-sk-helper`/FIDO2 support works out of the box.
- **Repositories**: a `build-pages-site` job assembles a dnf/yum repo
  (`Packages/` + `repodata/` + ready-made `stui.repo`) and a signed APT
  repo (`dists/stable/…` + `Release`/`InRelease` + public keyring) and
  publishes both to GitHub Pages on every release — the install URLs in
  the Installation section above always serve the latest version.

Requires the one-time setup listed below (Pages source = GitHub Actions,
the `github-pages` environment allowed to deploy from `v*` tags, and the
`APT_SIGNING_PRIVATE_KEY` secret for signed APT metadata).

### Local packaging (for testing)

```sh
./scripts/package-release.sh    # builds tarball + sha256 into dist/
./scripts/build-rpm.sh 1.2.3 dist/stui-v1.2.3-linux-amd64.tar.gz   # local RPM build
./scripts/build-deb.sh 1.2.3 dist/stui-v1.2.3-linux-amd64.tar.gz   # local DEB build (Linux)
```

One-time setup:

1. **GitHub Pages**: in the repository settings, set **Pages → Source** to
   **GitHub Actions** (the workflow deploys the package repositories to it
   on every release).
2. **APT repository signing** (optional but recommended): the workflow signs
   the APT `Release` file with a GPG key from repository secrets. Without
   it, the APT repo is published unsigned and users would need
   `[trusted=yes]` in their sources entry.

   ```sh
   gpg --batch --passphrase '' --quick-gen-key "stui APT repository <weewoo@kabelsalat.ch>" \
         default sign never
   gpg --armor --export-secret-keys > /tmp/stui-apt-key.asc
   gh secret set APT_SIGNING_PRIVATE_KEY < /tmp/stui-apt-key.asc
   shred -u /tmp/stui-apt-key.asc
   ```

   The public key is published automatically as
   `stui-archive-keyring.asc` on the Pages site.

## License

Apache License 2.0 — see [LICENSE](LICENSE).