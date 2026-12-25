class SlackRex < Formula
  desc "Fast, multi-workspace Slack terminal client and AI-agent bridge"
  homepage "https://github.com/kvkenyon/slack-rex"
  version "0.7.0"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.7.0/slack-rex_v0.7.0_darwin_arm64.tar.gz"
      sha256 "2d6b233bb54176a561f1b650c86d4439f05d7b468a5d9a5d5f89c10351d257fa"
    else
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.7.0/slack-rex_v0.7.0_darwin_amd64.tar.gz"
      sha256 "0680b0fa47e32c9a5be8d05c14ddf1725e59602f88cde67ae726e241166fcbdd"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.7.0/slack-rex_v0.7.0_linux_arm64.tar.gz"
      sha256 "c0e41d947adaf2e2a0b3e030d67417d4e5168718c67052d428e910c40aa1aae8"
    else
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.7.0/slack-rex_v0.7.0_linux_amd64.tar.gz"
      sha256 "7907ee2d275388cc03809aef7173a3a37eb528ce8afe4258183dd2aac1bff6f1"
    end
  end

  def install
    bin.install "slack-rex"
  end

  service do
    run [opt_bin/"slack-rex", "daemon"]
    keep_alive true
    log_path var/"log/slack-rex.log"
    error_log_path var/"log/slack-rex.log"
  end

  def caveats
    <<~EOS
      To authenticate a Slack workspace:
        slack-rex auth

      To run the background daemon via Homebrew services (or `slack-rex service install`):
        brew services start slack-rex

      Then launch the TUI in any terminal:
        slack-rex
    EOS
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/slack-rex version")
  end
end
