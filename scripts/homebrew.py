"""Render tcping-go.rb from GitHub's release API response on stdin."""

import json
import re
import sys


def formula(release):
    tag = release["tag_name"]
    if release["draft"] or release["prerelease"] or not re.fullmatch(r"v[0-9]+\.[0-9]+\.[0-9]+", tag):
        raise ValueError("expected a published stable release vX.Y.Z")

    assets = {asset["name"]: asset.get("digest") for asset in release["assets"]}
    lines = [
        "class TcpingGo < Formula",
        '  desc "Measure TCP connection and HTTP response times"',
        '  homepage "https://github.com/cloverstd/tcping"',
        f'  version "{tag[1:]}"',
        '  license "MIT"',
    ]
    for platform, system in [("macos", "darwin"), ("linux", "linux")]:
        lines.extend(["", f"  on_{platform} do"])
        for cpu, arch in [("arm", "arm64"), ("intel", "amd64")]:
            filename = f"tcping-{system}-{arch}-{tag}.tar.gz"
            digest = assets.get(filename) or ""
            if not re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
                raise ValueError(f"missing or invalid SHA-256 for {filename}")
            lines.extend([
                f"    on_{cpu} do",
                f'      url "https://github.com/cloverstd/tcping/releases/download/{tag}/{filename}"',
                f'      sha256 "{digest[7:]}"',
                "    end",
            ])
        lines.append("  end")
    lines.append('''
  conflicts_with "tcping", because: "both install a tcping binary"

  def install
    bin.install "tcping"
  end

  test do
    assert_match "version: v#{version}", shell_output("#{bin}/tcping --version")
  end
end
''')
    return "\n".join(lines)


if __name__ == "__main__":
    sys.stdout.write(formula(json.load(sys.stdin)))
