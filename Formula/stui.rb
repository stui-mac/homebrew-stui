class Stui < Formula
  desc "Custom Terminal SSH/SFTP Client with isolated OpenSSH & FIDO2/YubiKey support"
  homepage "https://github.com/noel/stui"
  version "0.2.6"
  license "Apache-2.0"

  on_macos do
    on_arm do
      url "https://github.com/stui-mac/homebrew-stui/releases/download/v0.2.6/stui-v0.2.6-darwin-arm64.tar.gz"
      sha256 "408a451f2f65ba1b9b7d859a45e119cf037a15a4e846f316846596ad023dcdd1"
    end
  end

  head "https://github.com/noel/stui.git", branch: "main"

  depends_on :macos
  depends_on "cmake" => :build if build.head?
  depends_on "go" => :build if build.head?
  depends_on "pkg-config" => :build if build.head?

  def install
    if build.head?
      # Build isolated OpenSSH bundle with static zlib, OpenSSL, libcbor, libfido2
      system "sh", "build-stui.sh"

      # Build stui Go binary
      system "go", "build", *std_go_args(ldflags: "-s -w -X main.Version=v#{version}"), "./cmd/stui"

      # Install bundled OpenSSH in libexec to avoid polluting global PATH
      (libexec/"openssh").install Dir["build/openssh/*"]
    else
      # Install pre-compiled binary
      bin.install "bin/stui"

      # Install private OpenSSH bundle in libexec
      (libexec/"openssh").install Dir["libexec/openssh/*"]
    end
  end

  def caveats
    <<~EOS
      stui bundles its own statically linked OpenSSH in:
        #{opt_libexec}/openssh

      It does NOT overwrite or shadow Apple's system /usr/bin/ssh.
    EOS
  end

  test do
    assert_match "stui", shell_output("#{bin}/stui --version")
    assert_predicate libexec/"openssh/bin/ssh", :exist?
    assert_predicate libexec/"openssh/libexec/ssh-sk-helper", :exist?
    assert_predicate libexec/"openssh/share/licenses/OpenSSH-LICENCE", :exist?
  end
end
