"""Exercise the local-to-cloud handoff without a GitHub account or signing key."""
import hashlib
import io
import json
import os
from pathlib import Path
import tarfile
import tempfile
import unittest
from unittest.mock import patch

import release


TAG = "v1.2.3"
HEAD = "a" * 40
MAC = release.mac_name(TAG)


def archive(path, cpu="0c000001", corrupt=False):
    files = {"tapit": bytes.fromhex("cffaedfe" + cpu), "LICENSE": b"test",
             "README.md": b"English", "README.zh-CN.md": b"Chinese"}
    files["SHA256SUMS"] = "".join(
        f"{hashlib.sha256(data).hexdigest()}  {name}\n" for name, data in files.items()
    ).encode()
    if corrupt:
        files["tapit"] += b"unexpected"
    with tarfile.open(path, "w:gz") as bundle:
        for name, data in files.items():
            item = tarfile.TarInfo(MAC[:-7] + "/" + name)
            item.size = len(data)
            item.mode = 0o755 if name == "tapit" else 0o644
            bundle.addfile(item, io.BytesIO(data))


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.dist = Path(folder.name)
        for mock in (patch.object(release, "DIST", self.dist),
                     patch.object(release, "gh"), patch.object(release.subprocess, "run"),
                     patch.object(release.time, "sleep"), patch("builtins.print"),
                     patch.dict(os.environ, GITHUB_EVENT_NAME="push", GITHUB_REF="refs/tags/" + TAG)):
            mock.start()
            self.addCleanup(mock.stop)

    def test_non_tag_runs_cannot_publish(self):
        for event in ("workflow_dispatch", "pull_request"):
            with patch.dict(os.environ, GITHUB_EVENT_NAME=event), self.assertRaises(SystemExit):
                release.publish(TAG)
        with patch.dict(os.environ, GITHUB_REF="refs/tags/v0.1.2"), self.assertRaises(SystemExit):
            release.publish(TAG)
        release.gh.assert_not_called()

    def test_only_complete_public_releases_can_skip_a_duplicate_tag_event(self):
        names = [*release.artifacts(TAG[1:], True), MAC, "SHA256SUMS"]
        data = {"isDraft": False, "isPrerelease": False,
                "assets": [{"name": n, "state": "uploaded", "size": 1} for n in names]}
        release.gh.return_value = json.dumps(data)
        release.verify_published(TAG)
        for change in ({"isDraft": True}, {"isPrerelease": True}, {"assets": data["assets"][:-1]}):
            release.gh.return_value = json.dumps({**data, **change})
            with self.assertRaises(SystemExit):
                release.verify_published(TAG)

    def test_wrong_commit_cannot_upload(self):
        release.gh.return_value = "b" * 40
        with patch.object(release, "output", return_value=HEAD), self.assertRaisesRegex(SystemExit, "remote tag"):
            release.upload_mac(TAG, HEAD, self.dist / MAC)
        self.assertEqual(release.gh.call_count, 1)

    def test_missing_mac_stops_publication(self):
        with patch.object(release, "read_draft", return_value=None), self.assertRaisesRegex(SystemExit, "Missing Mac"):
            release.fetch_mac(TAG, HEAD)
        release.gh.assert_not_called()
        release.subprocess.run.assert_not_called()

    def test_invalid_mac_archives(self):
        path = self.dist / MAC
        archive(path, cpu="07000001")
        with self.assertRaisesRegex(SystemExit, "Apple silicon"):
            release.verify_mac(path, TAG)
        archive(path, corrupt=True)
        with self.assertRaisesRegex(SystemExit, "checksum"):
            release.verify_mac(path, TAG)

    def test_only_matching_complete_draft_can_be_published(self):
        names = release.artifacts(TAG[1:], True)
        for name in names:
            (self.dist / name).write_text(name)
        sums = self.dist / "SHA256SUMS"
        sums.write_text(release.manifest(names))
        self.assertEqual(len(sums.read_text().splitlines()), 4)
        local = self.dist / MAC
        archive(local)
        content = local.read_bytes()
        local.unlink()
        draft = {"id": 1, "assets": [{"id": 42, "state": "uploaded", "name": MAC, "size": len(content),
                                     "digest": "sha256:" + hashlib.sha256(content).hexdigest()}]}

        def github(*args):
            if args[:2] == ("release", "upload"):
                name = Path(args[3]).name
                self.assertNotEqual(name, MAC)
                draft["assets"].append({"state": "uploaded", "name": name,
                                        "digest": "sha256:" + release.checksum(name)})
            else:
                self.assertEqual(args, ("release", "edit", TAG, "--draft=false", "--latest"))
                self.assertEqual(len(draft["assets"]), 6)
                self.assertEqual(sums.read_text(), release.manifest([names[0], MAC, *names[1:]]))
            return ""

        release.gh.side_effect = github
        release.subprocess.run.side_effect = lambda args, stdout, check: stdout.write(content)
        with patch.object(release, "tagged_head", return_value=HEAD), patch.object(
                release, "read_draft", return_value=draft):
            release.publish(TAG)
        self.assertEqual(release.gh.call_count, 6)
