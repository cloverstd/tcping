import unittest

from homebrew import formula


class HomebrewTest(unittest.TestCase):
    def setUp(self):
        self.release = {
            "tag_name": "v1.2.3",
            "draft": False,
            "prerelease": False,
            "assets": [
                {"name": f"tcping-{target}-v1.2.3.tar.gz", "digest": "sha256:" + str(i) * 64}
                for i, target in enumerate(["linux-amd64", "darwin-arm64", "darwin-amd64", "linux-arm64"])
            ],
        }

    def test_assets(self):
        content = formula(self.release)
        self.assertIn('version "1.2.3"', content)
        for asset in self.release["assets"]:
            self.assertIn(f'/v1.2.3/{asset["name"]}"\n      sha256 "{asset["digest"][7:]}"', content)

    def test_reject_bad_release(self):
        for change in [{"tag_name": "v1.2.3-beta"}, {"draft": True}, {"prerelease": True}, {"assets": []}]:
            with self.assertRaises(ValueError):
                formula({**self.release, **change})
        self.release["assets"][0]["digest"] = "sha256:invalid"
        with self.assertRaises(ValueError):
            formula(self.release)
