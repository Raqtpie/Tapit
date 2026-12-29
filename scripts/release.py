"""Validate Tapit release inputs, assemble artifacts and publish a verified tag."""
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile

APP = Path("mobile/app")
DIST = Path("dist")
INCOMING = Path("incoming")
TAG = re.compile(r"v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)")


def require(ok, message):
    if not ok:
        raise SystemExit(message)


def output(*args):
    return subprocess.check_output(args, text=True).strip()


def gh(*args):
    return output("gh", *args)


def version_tuple(tag):
    match = TAG.fullmatch(tag)
    require(match, f"Expected a stable vX.Y.Z version, got {tag}")
    return tuple(map(int, match.groups()))


def release_notes(tag):
    text = Path("CHANGELOG.md").read_text(encoding="utf-8")
    releases = re.split(r"^## ", text, flags=re.MULTILINE)
    sections = [s.partition("\n")[2].strip() for s in releases if s.startswith(f"[{tag[1:]}](")]
    require(len(sections) == 1, f"Expected one CHANGELOG section for {tag}")
    english, _, chinese = sections[0].partition("\n### 中文\n")
    require(english.strip() and chinese.strip(), "Missing English or Chinese release notes")
    return f"## 中文\n\n{chinese.strip()}\n\n## English\n\n{english.strip()}"


def check_tag(tag):
    require(os.environ.get("GITHUB_EVENT_NAME") == "push" and
            os.environ.get("GITHUB_REF") == f"refs/tags/{tag}", "Only the matching tag push can publish")
    head = output("git", "rev-parse", "HEAD")
    require(gh("api", f"repos/{{owner}}/{{repo}}/commits/{tag}", "--jq", ".sha") == head,
            "The remote tag does not point to this build")
    return head


def prepare(tag, app):
    version = tag[1:]
    package = json.loads((APP / "package.json").read_text())
    lock = json.loads((APP / "package-lock.json").read_text())
    go = Path("internal/release/release.go").read_text()
    require(package["version"] == lock["version"] == lock["packages"][""]["version"] == version
            and re.search(r'^\s*Version\s*=\s*"' + re.escape(version) + '"', go, re.MULTILINE),
            "Go, Expo, npm and package-lock versions must match")
    require(app["android"]["package"] == "io.github.raqtpie.tapit", "Unexpected Android application ID")
    cert = re.findall(r"^[a-f0-9]{64}$", Path("SECURITY.md").read_text(), re.MULTILINE)
    require(len(cert) == 1, "Missing or ambiguous signing certificate fingerprint")
    if os.environ["GITHUB_EVENT_NAME"] == "push":
        check_tag(tag)
        subprocess.run(["git", "merge-base", "--is-ancestor", "HEAD", "origin/main"], check=True)
        release_notes(tag)
        previous = gh("release", "view", "--json", "tagName", "--jq", ".tagName")
        require(version_tuple(tag) > version_tuple(previous), "Version must be newer than Latest")
        prior = json.loads(output("git", "show", f"{previous}:mobile/app/app.json"))["expo"]
        require(app["android"]["versionCode"] > prior["android"]["versionCode"],
                "Increase android.versionCode before tagging")
    print(f"version={version}")
    print(f"certificate={cert[0]}")


def artifacts(version, signed):
    apk = f"tapit-{version}-android-arm64" + (".apk" if signed else "-unsigned.apk")
    return [apk, f"tapit-{version}-darwin-arm64.tar.gz",
            *[f"tapit-server-{version}-{platform}" for platform in ("darwin-arm64", "linux-amd64", "linux-arm64")]]


def checksum(name):
    return hashlib.sha256((DIST / name).read_bytes()).hexdigest()


def bundle(version, signed):
    names = artifacts(version, signed)
    original = "signed.apk" if signed else "app-release-unsigned.apk"
    expected = {"app-release-unsigned.apk", original, *names[1:]}
    require({p.name for p in INCOMING.iterdir()} == expected, "Unexpected build artifacts")
    DIST.mkdir()
    for source, name in zip([original, *names[1:]], names):
        path = INCOMING / source
        require(path.is_file() and not path.is_symlink() and path.stat().st_size, f"Invalid {source}")
        shutil.copyfile(path, DIST / name)
    subprocess.run([sys.executable, APP / "tool/check-android-release.py", DIST / names[0]], check=True)
    (DIST / "SHA256SUMS").write_text("".join(f"{checksum(n)}  {n}\n" for n in names))
    subprocess.run(["sha256sum", "-c", "SHA256SUMS"], cwd=DIST, check=True)


def publish(tag):
    head = check_tag(tag)
    notes = release_notes(tag)
    names = [*artifacts(tag[1:], True), "SHA256SUMS"]
    require({p.name for p in DIST.iterdir()} == set(names), "Unexpected release files")
    digests = {name: "sha256:" + checksum(name) for name in names}
    releases = "repos/{owner}/{repo}/releases"

    def read_draft():
        rid = gh("api", releases, "--paginate", "--jq", f'.[] | select(.tag_name == "{tag}") | .id')
        if not rid:
            return None
        require(rid.isdigit(), "Multiple releases for this tag")
        data = json.loads(gh("api", f"{releases}/{rid}"))
        require(data["draft"] and data["target_commitish"] == head and data["name"] == f"Tapit {tag}"
                and data["body"].strip() == notes, "Refusing to change a published or unrelated release")
        return data

    draft = read_draft()
    if not draft:
        with tempfile.TemporaryDirectory() as folder:
            file = Path(folder) / "notes.md"
            file.write_text(notes, encoding="utf-8")
            gh("release", "create", tag, "--verify-tag", "--target", head, "--draft",
               "--title", f"Tapit {tag}", "--notes-file", str(file))
        draft = read_draft()
    require(draft, "Release draft was not created")
    existing = {a["name"] for a in draft["assets"]}
    for name in names:
        if name not in existing:
            gh("release", "upload", tag, str(DIST / name))
    updated = read_draft()
    require(updated and updated["id"] == draft["id"], "Release draft changed")
    remote = {a["name"]: a["digest"] for a in updated["assets"] if a["state"] == "uploaded"}
    require(remote == digests and len(updated["assets"]) == len(names), "Release asset checksum mismatch")
    check_tag(tag)
    print(gh("release", "edit", tag, "--draft=false", "--latest"))


if __name__ == "__main__":
    app = json.loads((APP / "app.json").read_text())["expo"]
    tag = "v" + app["version"]
    version_tuple(tag)
    if sys.argv[1:] == ["prepare"]:
        prepare(tag, app)
    elif sys.argv[1:] == ["bundle"]:
        bundle(app["version"], os.environ["GITHUB_EVENT_NAME"] == "push")
    elif sys.argv[1:] == ["publish"]:
        publish(tag)
    else:
        raise SystemExit("Expected prepare, bundle or publish")
