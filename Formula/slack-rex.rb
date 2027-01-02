class SlackRex < Formula
  desc "Fast, multi-workspace Slack terminal client and AI-agent bridge"
  homepage "https://github.com/kvkenyon/slack-rex"
  version "0.8.0"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.8.0/slack-rex_v0.8.0_darwin_arm64.tar.gz"
      sha256 "cc2d399f9b2622dde03f2c143b13c2ec8f5cc47c874a834636cc5172c665fc50"
    else
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.8.0/slack-rex_v0.8.0_darwin_amd64.tar.gz"
      sha256 "206c4027572516c93e41f9113e070eb2d59e1cf06d5072060bc140e155210f5e"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.8.0/slack-rex_v0.8.0_linux_arm64.tar.gz"
      sha256 "380c7a370986e3cfbe0aa5ca2e916e58e9d831d437b914291639c91075585d39"
    else
      url "https://github.com/kvkenyon/slack-rex/releases/download/v0.8.0/slack-rex_v0.8.0_linux_amd64.tar.gz"
      sha256 "7466b22938e0f619dbc4c0a521d666051b6df0b3cde9a61048607a4e039a26d5"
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
