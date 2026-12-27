class Stui < Formula
  desc "Terminal SSH/SFTP client with FIDO2/YubiKey support"
  homepage "https://github.com/noel/stui"
  version "0.6.1"
  license "Apache-2.0"

  head "https://github.com/noel/stui.git", branch: "main"

  depends_on "go" => :build if build.head?
  depends_on "openssh"

  on_macos do
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.6.1/stui-v0.6.1-darwin-arm64.tar.gz"
      sha256 "4a15a4844df3ec23ef0ea6c0025050ad67460f672a6e95597aee3c42260c4476"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.6.1/stui-v0.6.1-linux-amd64.tar.gz"
      sha256 "a68476de0011c8e985f4cf4f1eec6abd0a8314ebd985a9908f6df943a21630cb"
    end
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.6.1/stui-v0.6.1-linux-arm64.tar.gz"
      sha256 "8b3b57585c1024d15d90d14594d031cf65e37f1f1cc772079167c9040835df6e"
    end
  end

  def install
    if build.head?
      # Build stui Go binary; OpenSSH comes from the "openssh" dependency
      system "go", "build", *std_go_args(ldflags: "-s -w -X main.Version=v#{version}"), "./cmd/stui"
    else
      # Install pre-compiled binary. The release tarball nests it under
      # bin/, but Homebrew collapses archives that contain a single
      # top-level directory, so locate it by name to handle both layouts.
      stui_bin = Dir.glob(buildpath/"**/stui").first
      odie "stui binary not found in release archive" if stui_bin.nil?
      bin.install stui_bin
    end
  end

  def caveats
    return "" if OS.linux?
    <<~EOS
      stui uses the OpenSSH client from the "openssh" dependency
      (#{formula_opt_bin("openssh")}/ssh).

      Homebrew's openssh is keg-only, so it does not shadow or replace
      Apple's system /usr/bin/ssh. To make stui prefer Homebrew's ssh
      (e.g. for FIDO2/YubiKey support), put it first on your PATH:
        export PATH="#{formula_opt_bin("openssh")}:$PATH"
    EOS
  end

  test do
    assert_match "stui", shell_output("#{bin}/stui --version")
    assert_match "OpenSSH", shell_output("#{formula_opt_bin("openssh")}/ssh -V 2>&1")
  end
end
