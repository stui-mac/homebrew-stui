# Homebrew Distribution Guide for stui

This guide explains how `stui` (including its isolated, custom-built OpenSSH bundle with FIDO2/YubiKey support) is packaged and distributed to other macOS systems using **Homebrew**.

---

## 1. Distribution Architecture & Safety

`stui` relies on a custom statically compiled OpenSSH distribution (OpenSSL, libcbor, libfido2, zlib) located under `build/openssh/`.

### Key Design Principles:
- **No System SSH Shadowing**: Homebrew installs `stui` into `$(brew --prefix)/bin/stui`, while the OpenSSH bundle is placed into `$(brew --prefix)/opt/stui/libexec/openssh/` (or `#{libexec}/openssh/`).
- **Private Subprocesses**: `ssh`, `ssh-keygen`, `ssh-add`, `ssh-agent`, `sftp`, and `ssh-sk-helper` are **not** linked into `$(brew --prefix)/bin` or the user's `$PATH`.
- **Relocatable Discovery**: At runtime, `stui` resolves the bundle relative to its executable (`../libexec/openssh`), dynamically setting `SSH_SK_HELPER` on each invocation.

---

## 2. Quick Start: Setting Up a Homebrew Tap

Homebrew distributes third-party software via **Taps** (Git repositories on GitHub named `homebrew-<name>`).

### Step 1: Create a Tap Repository
Create a new public GitHub repository named `homebrew-stui`:
```
https://github.com/<your-username>/homebrew-stui
```

### Step 2: Add the Formula
Add `Formula/stui.rb` from this repository to your tap repository at `Formula/stui.rb`:

```ruby
class Stui < Formula
  desc "Custom Terminal SSH/SFTP Client with isolated OpenSSH & FIDO2/YubiKey support"
  homepage "https://github.com/<your-username>/stui"
  version "0.1.0"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/<your-username>/stui/releases/download/v0.1.0/stui-v0.1.0-darwin-arm64.tar.gz"
      sha256 "<arm64-sha256-hash>"
    end
    on_intel do
      url "https://github.com/<your-username>/stui/releases/download/v0.1.0/stui-v0.1.0-darwin-amd64.tar.gz"
      sha256 "<x86_64-sha256-hash>"
    end
  end

  head "https://github.com/<your-username>/stui.git", branch: "main"

  depends_on :macos
  depends_on "cmake" => :build if build.head?
  depends_on "go" => :build if build.head?
  depends_on "pkg-config" => :build if build.head?

  def install
    if build.head?
      system "sh", "build-stui.sh"
      system "go", "build", *std_go_args(ldflags: "-s -w -X main.Version=v#{version}"), "./cmd/stui"
      (libexec/"openssh").install Dir["build/openssh/*"]
    else
      bin.install "bin/stui"
      (libexec/"openssh").install Dir["libexec/openssh/*"]
    end
  end

  test do
    assert_match "stui", shell_output("#{bin}/stui --version")
    assert_predicate libexec/"openssh/bin/ssh", :exist?
    assert_predicate libexec/"openssh/libexec/ssh-sk-helper", :exist?
    assert_predicate libexec/"openssh/share/licenses/OpenSSH-LICENCE", :exist?
  end
end
```

---

## 3. Installing `stui` on Other Macs

Other Mac users can install and use `stui` with simple Homebrew commands:

```bash
# 1. Add your tap
brew tap <your-username>/stui

# 2. Install stui
brew install stui

# 3. Run stui
stui
```

### Upgrading:
```bash
brew upgrade stui
```

### Building from Source via Homebrew:
```bash
brew install --build-from-source stui
# or develop against main branch:
brew install --HEAD stui
```

---

## 4. Release & Dependency Management via GitHub UI

### A. Updating SSH Dependencies from GitHub Web Page
You can update any of the upstream SSH toolchain dependencies (OpenSSH, OpenSSL, libcbor, libfido2, zlib) directly from your browser:
1. Go to your GitHub repository -> **Actions** tab.
2. Select **Update SSH Dependencies** in the left sidebar.
3. Click **Run workflow**:
   - Provide the new tag/branch for any dependency you want to update (e.g. `V_10_7_P1` or `openssl-4.2.0`), or leave blank to keep unchanged.
   - Choose the action:
     - `direct_commit` (default): Commits and pushes directly to `main` upon successful verification across macOS runners.
     - `create_pr`: Opens a Pull Request for review.
     - `verify_only`: Tests compilation and validation on macOS runners without modifying files.
4. Click the green **Run workflow** button. GitHub will build, test, and apply the updates automatically.

---

### B. Triggering Releases from GitHub Web Page
You can build and publish a new release directly from the GitHub web page without running CLI commands:
1. Go to your GitHub repository -> **Actions** tab.
2. Select **Release & Distribute to Homebrew**.
3. Click **Run workflow**:
   - Enter the version number (e.g. `0.2.0` or `v0.2.0`).
   - (Optional) Toggle draft or pre-release checkboxes.
4. Click **Run workflow**.
5. The workflow will:
   - Build and test `stui` and the isolated OpenSSH bundle on Apple Silicon (`arm64`) and Intel (`x86_64`) macOS runners.
   - Package `.tar.gz` and compute SHA256 hashes.
   - Publish the GitHub Release with downloadable tarballs.
   - Print the exact `Formula/stui.rb` snippet (with computed SHA256 hashes) directly in the GitHub Actions **Summary** tab for instant copy-pasting to your tap repository!

---

### C. Triggering Releases via Git Tag Push (CLI)
You can also trigger a release from your terminal by pushing a git tag:
```bash
git tag v0.2.0
git push origin v0.2.0
```

---

### D. Local Release Packaging
You can build the release tarball locally on macOS using:
```bash
# Build release archive for current machine architecture:
./scripts/package-release.sh 0.1.0

# Or with Apple Developer ID signing:
./scripts/package-release.sh 0.1.0 "Developer ID Application: Your Name (TEAM_ID)"
```
This produces:
- `dist/stui-v0.1.0-darwin-<arch>.tar.gz`
- `dist/stui-v0.1.0-darwin-<arch>.tar.gz.sha256`
