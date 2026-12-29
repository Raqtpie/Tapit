"""Validate Tapit release inputs, assemble artifacts and publish a verified tag."""
import hashlib
import json
import os
from pathlib import Path
import platform
import re
import shutil
import subprocess
import sys
import tarfile
import tempfile
import time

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


def tagged_head(tag):
    head = output("git", "rev-parse", "HEAD")
    require(gh("api", f"repos/{{owner}}/{{repo}}/commits/refs/tags/{tag}", "--jq", ".sha") == head,
            "The remote tag does not point to this build")
    return head


def check_tag(tag):
    require(os.environ.get("GITHUB_EVENT_NAME") == "push" and
            os.environ.get("GITHUB_REF") == f"refs/tags/{tag}", "Only the matching tag push can publish")
    return tagged_head(tag)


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
    if os.environ.get("GITHUB_EVENT_NAME") == "push":
        check_tag(tag)
        subprocess.run(["git", "merge-base", "--is-ancestor", "HEAD", "origin/main"], check=True)
        release_notes(tag)
        previous = gh("release", "view", "--json", "tagName", "--jq", ".tagName")
        # Creating a tag in the Releases UI can deliver a push for an already public build.
        if previous == tag:
            verify_published(tag)
            print("published=true")
            return
        require(version_tuple(tag) > version_tuple(previous), "Version must be newer than Latest")
        prior = json.loads(output("git", "show", f"{previous}:mobile/app/app.json"))["expo"]
        require(app["android"]["versionCode"] > prior["android"]["versionCode"],
                "Increase android.versionCode before tagging")
    print(f"version={version}")
    print(f"certificate={cert[0]}")


def artifacts(version, signed):
    apk = f"tapit-{version}-android-arm64" + (".apk" if signed else "-unsigned.apk")
    return [apk,
            *[f"tapit-server-{version}-{platform}" for platform in ("darwin-arm64", "linux-amd64", "linux-arm64")]]


def checksum(name):
    return hashlib.sha256((DIST / name).read_bytes()).hexdigest()


def manifest(names):
    return "".join(f"{checksum(n)}  {n}\n" for n in names)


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
    (DIST / "SHA256SUMS").write_text(manifest(names))
    subprocess.run(["sha256sum", "-c", "SHA256SUMS"], cwd=DIST, check=True)


def mac_name(tag):
    return f"tapit-{tag[1:]}-darwin-arm64.tar.gz"


def verify_published(tag):
    data = json.loads(gh("release", "view", tag, "--json", "isDraft,isPrerelease,assets"))
    expected = {*artifacts(tag[1:], True), mac_name(tag), "SHA256SUMS"}
    uploaded = {a["name"] for a in data["assets"] if a["state"] == "uploaded" and a["size"] > 0}
    require(not data["isDraft"] and not data["isPrerelease"] and uploaded == expected
            and len(data["assets"]) == len(expected), "Existing release is incomplete")


def verify_mac(path, tag):
    """Read the expected CLI and its checksums without unpacking or executing the upload."""
    prefix = mac_name(tag)[:-len(".tar.gz")] + "/"
    expected = {"tapit", "LICENSE", "README.md", "README.zh-CN.md", "SHA256SUMS"}
    files = {}
    with tarfile.open(path, "r|gz") as archive:
        for item in archive:
            if item.isdir() and item.name.rstrip("/") == prefix[:-1]:
                continue
            name = item.name[len(prefix):]
            require(item.isfile() and item.name.startswith(prefix) and name in expected and
                    name not in files and 0 < item.size <= 100_000_000, "Unexpected Mac archive entry")
            files[name] = archive.extractfile(item).read()
            if name == "tapit":
                require(item.mode & 0o111 and files[name][:8] == bytes.fromhex("cffaedfe0c000001"),
                        "Expected an executable Apple silicon CLI")
    require(files.keys() == expected, "Incomplete Mac archive")
    sums = files.pop("SHA256SUMS").decode().splitlines()
    require(sorted(sums) == sorted(f"{hashlib.sha256(data).hexdigest()}  {name}"
                                   for name, data in files.items()), "Mac archive checksum mismatch")


RELEASES = "repos/{owner}/{repo}/releases"


def read_draft(tag, head):
    rid = gh("api", RELEASES, "--paginate", "--jq", f'.[] | select(.tag_name == "{tag}") | .id')
    if not rid:
        return None
    require(rid.isdigit(), "Multiple releases for this tag")
    data = json.loads(gh("api", f"{RELEASES}/{rid}"))
    require(data["draft"] and data["target_commitish"] == head and data["name"] == f"Tapit {tag}"
            and (data["body"] or "").replace("\r\n", "\n").strip() == release_notes(tag),
            "Refusing to change a published or unrelated release")
    return data


def upload_mac(tag, head, path):
    require(tagged_head(tag) == head, "The tagged commit changed during the build")
    draft = read_draft(tag, head)
    if not draft:
        with tempfile.TemporaryDirectory() as folder:
            notes = Path(folder) / "notes.md"
            notes.write_text(release_notes(tag), encoding="utf-8")
            gh("release", "create", tag, "--verify-tag", "--target", head, "--draft",
               "--title", f"Tapit {tag}", "--notes-file", str(notes))
        draft = read_draft(tag, head)
    require(draft, "Release draft was not created")
    require(not any(a["name"] == path.name for a in draft["assets"]), "The draft already has a Mac CLI")
    digest = "sha256:" + hashlib.sha256(path.read_bytes()).hexdigest()
    gh("release", "upload", tag, str(path))
    updated = read_draft(tag, head)
    require(updated and updated["id"] == draft["id"] and any(
        a["name"] == path.name and a["state"] == "uploaded" and a["digest"] == digest
        for a in updated["assets"]), "Mac upload checksum mismatch")


def mac(tag, app, upload):
    require(platform.system() == "Darwin" and platform.machine() == "arm64", "Run on an Apple silicon Mac")
    subprocess.run(["git", "diff", "--quiet", "HEAD", "--"], check=True)
    prepare(tag, app)
    head = tagged_head(tag) if upload else output("git", "rev-parse", "HEAD")
    if upload:
        release_notes(tag)
    # Isolate the build from untracked files and local signing configuration.
    with tempfile.TemporaryDirectory() as folder:
        root = Path(folder)
        source = root / "source.tar"
        subprocess.run(["git", "archive", "-o", source, head], check=True)
        subprocess.run(["tar", "-xf", source], cwd=root, check=True)
        tests = sorted(root.glob("internal/agents/cc/mod/*.test.mjs"))
        require(tests, "Missing desktop agent tests")
        subprocess.run(["node", "--test", *tests], cwd=root, check=True)
        subprocess.run(["make", "check", "GOFLAGS=-mod=readonly -p=2"], cwd=root, check=True)
        subprocess.run(["make", "package"], cwd=root, check=True)
        subprocess.run(["./scripts/smoke.sh"], cwd=root, check=True)
        path = root / "dist" / mac_name(tag)
        verify_mac(path, tag)
        DIST.mkdir(exist_ok=True)
        for name in (path.name, path.name + ".sha256"):
            shutil.copyfile(path.parent / name, DIST / name)
        print(f"Verified {DIST / path.name} at {head}")
        if upload:
            upload_mac(tag, head, path)


def fetch_mac(tag, head):
    name = mac_name(tag)
    for attempt in range(21):
        draft = read_draft(tag, head)
        assets = [a for a in draft["assets"] if a["name"] == name and a["state"] == "uploaded"] if draft else []
        if assets:
            break
        if attempt == 20:
            raise SystemExit("Missing Mac CLI. Run python3 scripts/release.py mac --upload on the tagged "
                             "Mac checkout, then re-run the publish job.")
        print("Waiting for the verified Mac CLI in the release draft...", flush=True)
        time.sleep(15)
    require(len(assets) == 1 and 0 < assets[0]["size"] <= 64_000_000, "Unexpected Mac asset")
    asset = assets[0]
    target = DIST / name
    with target.open("xb") as file:
        subprocess.run(["gh", "api", f"{RELEASES}/assets/{asset['id']}", "-H",
                        "Accept: application/octet-stream"], stdout=file, check=True)
    require("sha256:" + checksum(name) == asset["digest"], "Mac download checksum mismatch")
    verify_mac(target, tag)
    return draft


def publish(tag):
    head = check_tag(tag)
    names = artifacts(tag[1:], True)
    require({p.name for p in DIST.iterdir()} == {*names, "SHA256SUMS"}, "Unexpected release files")
    require((DIST / "SHA256SUMS").read_text() == manifest(names), "Cloud artifact checksum mismatch")
    draft = fetch_mac(tag, head)
    names.insert(1, mac_name(tag))
    (DIST / "SHA256SUMS").write_text(manifest(names))
    names.append("SHA256SUMS")
    digests = {name: "sha256:" + checksum(name) for name in names}
    existing = {a["name"]: a["digest"] for a in draft["assets"]}
    require(existing.items() <= digests.items(), "Unexpected or mismatched draft files")
    for name in names:
        if name not in existing:
            gh("release", "upload", tag, str(DIST / name))
    updated = read_draft(tag, head)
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
    elif sys.argv[1:] in (["mac"], ["mac", "--upload"]):
        mac(tag, app, "--upload" in sys.argv)
    elif sys.argv[1:] == ["publish"]:
        publish(tag)
    else:
        raise SystemExit("Expected prepare, bundle, mac [--upload] or publish")
