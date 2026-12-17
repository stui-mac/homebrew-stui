class Stui < Formula
  desc "Terminal SSH/SFTP client with FIDO2/YubiKey support"
  homepage "https://github.com/noel/stui"
  version "0.2.6"
  license "Apache-2.0"

  head "https://github.com/noel/stui.git", branch: "main"

  depends_on "go" => :build if build.head?
  depends_on :macos
  depends_on "openssh"

  on_macos do
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.2.6/stui-v0.2.6-darwin-arm64.tar.gz"
      sha256 "408a451f2f65ba1b9b7d859a45e119cf037a15a4e846f316846596ad023dcdd1"
    end
  end

  def install
    if build.head?
      # Build stui Go binary; OpenSSH comes from the "openssh" dependency
      system "go", "build", *std_go_args(ldflags: "-s -w -X main.Version=v#{version}"), "./cmd/stui"
    else
      # Install pre-compiled binary
      bin.install "bin/stui"
    end
  end

  def caveats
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
