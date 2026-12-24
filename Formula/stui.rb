class Stui < Formula
  desc "Terminal SSH/SFTP client with FIDO2/YubiKey support"
  homepage "https://github.com/noel/stui"
  version "0.5.1"
  license "Apache-2.0"

  head "https://github.com/noel/stui.git", branch: "main"

  depends_on "go" => :build if build.head?
  depends_on "openssh"

  on_macos do
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.1/stui-v0.5.1-darwin-arm64.tar.gz"
      sha256 "f9d5ee890a83a30f812d934baf928afe2e28b829fa712a4448f1a918f924eade"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.1/stui-v0.5.1-linux-amd64.tar.gz"
      sha256 "8a4635bcb875fcdbeff71649819816572e8f46986193ea1fa36027b1ee25b161"
    end
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.1/stui-v0.5.1-linux-arm64.tar.gz"
      sha256 "08b144e9ce8901729614de66ed1a1a29c373e5bf5c4f75bc27b7ee4b884384ce"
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
