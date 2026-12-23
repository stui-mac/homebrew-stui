class Stui < Formula
  desc "Terminal SSH/SFTP client with FIDO2/YubiKey support"
  homepage "https://github.com/noel/stui"
  version "0.5.0"
  license "Apache-2.0"

  head "https://github.com/noel/stui.git", branch: "main"

  depends_on "go" => :build if build.head?
  depends_on "openssh"

  on_macos do
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.0/stui-v0.5.0-darwin-arm64.tar.gz"
      sha256 "eb8a3d2c766885746113ba0cc3e9130525c5d5ad97aadd0cf31574e2e23bd23b"
    end
  end

  on_linux do
    on_intel do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.0/stui-v0.5.0-linux-amd64.tar.gz"
      sha256 "8641cb42b26a7d781fb25ac19a8580e599c4ee6412cfa068cc9f0a08617677c5"
    end
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.5.0/stui-v0.5.0-linux-arm64.tar.gz"
      sha256 "bba792e40f6e320c18f5e67c63e2b73c7442eaf6b3fe85ea71e3e40cf2efe1ad"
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
