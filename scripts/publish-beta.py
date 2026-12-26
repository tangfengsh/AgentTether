#!/usr/bin/env python3
"""Build from the committed tree. With --publish, update the single beta prerelease."""
import argparse
import fcntl
import gzip
import hashlib
import json
import os
from pathlib import Path
import re
import plistlib
import shutil
import subprocess
import tarfile
import tempfile
from zipfile import ZipFile, ZIP_DEFLATED

ROOT = Path(__file__).resolve().parents[1]
TAG = "v0.1.0-beta"
SETUP = "AgentTether-Setup.zip"
APP = "harmony/AppScope/app.json5"
OTA = "frontend/ota-version.json"
OTA_SCRIPT = "harmony/entry/src/main/resources/rawfile/harmony-ota.js"
HAP = re.compile(r"AgentTether-harmony-\d+\.\d+\.\d+-(\d+)(?:-unsigned)?\.hap")
EXTRA = re.compile(
    r"(?:AgentTether-(?:Harmony|Windows|macOS|Start-macOS|Setup-old|Setup-new)-\d+\.zip|"
    r"AgentTether-Start-Ubuntu-(?:amd64|arm64)-\d+\.deb|AgentTether-Start-\d+\.cmd|AgentTether-Linux-\d+\.deb|AgentTether-Android-arm64-\d+\.apk|"
    r"AgentTether-iPhone-unsigned-\d+\.ipa|SHA256SUMS-\d+\.txt)"
)


def output(*args):
    return subprocess.check_output(args, cwd=ROOT, text=True).strip()


def api(path, *args):
    result = output("gh", "api", "repos/{owner}/{repo}/" + path, *args)
    return json.loads(result) if result else None


def releases():
    pages = api("releases?per_page=100", "--paginate", "--slurp")
    return [release for page in pages for release in page]


def beta(rows):
    current = next((item for item in rows if item["tag_name"] == TAG), None)
    if current and (current.get("immutable") or not current["prerelease"]):
        raise ValueError("Refusing to replace a stable or immutable release")
    return current


def next_build(rows, floor):
    # Count the last announced build even if someone removed its HAP.
    highest = 0
    for item in rows:
        if item["tag_name"] == TAG:
            match = re.search(r"build (\d+)\b", item["name"] or "", re.I)
            if match:
                highest = max(highest, int(match[1]))
        elif item["draft"] or item["prerelease"] or not item["tag_name"].startswith("harmony-v"):
            continue
        for asset in item["assets"]:
            match = HAP.fullmatch(asset["name"])
            if match and asset["state"] == "uploaded":
                highest = max(highest, int(match[1]))
            elif item["tag_name"] == TAG and EXTRA.fullmatch(asset["name"]):
                # Incomplete uploads reserve their number until the next successful rollover.
                highest = max(highest, int(asset["name"].rsplit("-", 1)[1].split(".")[0]))
    code = max(floor, highest + 1)
    if not 0 < code <= 2147483647:
        raise ValueError("Invalid HarmonyOS versionCode")
    return code


def digest(path):
    hash_ = hashlib.sha256()
    with path.open("rb") as file:
        for piece in iter(lambda: file.read(1024 * 1024), b""):
            hash_.update(piece)
    return hash_.hexdigest()


def mobile_versions(src, previous):
    """Number the shell and the web UI independently, starting at their source versions.

    The previous successful rolling release is the checkpoint. Retries and
    backend-only releases must not produce new user-visible mobile versions.
    """
    app = json.loads((src / APP).read_text())["app"]
    version = app.pop("versionName")
    app.pop("versionCode")
    ota = json.loads((src / OTA).read_text())
    if not re.fullmatch(r"\d+\.\d+\.\d+", version) or type(ota) is not int or not 1 <= ota <= 999999999:
        raise ValueError("Invalid HarmonyOS or OTA version")

    def fingerprint(paths, metadata=None):
        result = hashlib.sha256(json.dumps(metadata, sort_keys=True).encode())
        for path in sorted(paths):
            if path.is_file() and ".test." not in path.name:
                result.update(path.relative_to(src).as_posix().encode() + b"\0" + digest(path).encode())
        return result.hexdigest()

    # The input tree is a clean git archive, before compilation and signing.
    native = fingerprint((p for p in (src / "harmony").rglob("*") if p != src / APP), app)
    web = [src / OTA_SCRIPT]
    for path in ("src", "public", "scripts"):
        web.extend((src / "frontend" / path).rglob("*"))
    web.extend(src / "frontend" / name for name in ("index.ts", "app.config.ts", "package.json", "package-lock.json"))
    ui = fingerprint(web)
    match = re.search(r"<!-- agenttether-mobile (\d+\.\d+\.\d+) ([a-f0-9]{64}) ([1-9]\d{0,8}) ([a-f0-9]{64}) -->",
                      (previous or {}).get("body") or "")
    if match:
        old_version, old_native, old_ota, old_ui = match.groups()
        prior = list(map(int, old_version.split(".")))
        prior[2] += int(native != old_native)
        version = ".".join(map(str, max(prior, list(map(int, version.split("."))))))
        ota = max(ota, int(old_ota) + int(ui != old_ui))
    return version, ota, f"<!-- agenttether-mobile {version} {native} {ota} {ui} -->"


def mac_start(src, setup, target):
    """Bundle both native Mac architectures and the assets required by hub local."""
    required = {"hub-native/web/index.html", "hub-native/AgentTether-Windows-x64.zip"}
    for arch in ("amd64", "arm64"):
        required.add(f"hub-native/agenttether-hub-darwin-{arch}")
        required.add(f"workers/agenttether-worker-darwin-{arch}")
    prefix = "AgentTether-Setup/"
    folder = "AgentTether-Start/"
    with ZipFile(setup) as bundle, ZipFile(target, "w", ZIP_DEFLATED) as out:
        out.write(src / "scripts/quick-start.command", folder + "Start.command")
        out.write(src / "LICENSE", folder + "LICENSE")
        for item in bundle.infolist():
            if item.is_dir() or not item.filename.startswith(prefix):
                continue
            name = item.filename[len(prefix):]
            if name in required or name.startswith("hub-native/web/"):
                data = bundle.read(item)
                required.discard(name)
                item.filename = folder + name
                out.writestr(item, data)
        if required:
            raise ValueError(f"Missing Mac startup files: {sorted(required)}")


def mobile_build(work, revision, code, run_id):
    if not run_id:
        if api("commits/master")["sha"] != revision:
            raise ValueError("The mobile workflow needs the published master revision")
        result = output("gh", "workflow", "run", "mobile.yml", "--ref", "master", "-f", f"build={code}")
        match = re.search(r"/actions/runs/(\d+)", result)
        if not match:
            raise ValueError("Check Actions for the dispatched run and retry with --mobile-run ID")
        run_id = int(match[1])
    print(f"Using mobile workflow {run_id} for build {code}", flush=True)
    run = api(f"actions/runs/{run_id}")
    if (run["head_sha"] != revision or run["path"] != ".github/workflows/mobile.yml"
            or run["event"] != "workflow_dispatch" or run["head_branch"] != "master"):
        raise ValueError("Mobile artifacts must come from this master revision and workflow")
    subprocess.run(["gh", "run", "watch", str(run_id), "--exit-status", "--interval", "15"], check=True)
    subprocess.run(["gh", "run", "download", str(run_id), "-D", work / "mobile"], check=True)


def package_mobile(work, dest, code):
    mobile = work / "mobile"
    source = mobile / f"mobile-ios/AgentTether-iPhone-{code}-unsigned.ipa"
    with ZipFile(source) as z:
        prefix = "Payload/AgentTether.app/"
        info = plistlib.loads(z.read(prefix + "Info.plist"))
        if (info["CFBundleIdentifier"] != "com.agenttether.mobile" or info["CFBundleVersion"] != str(code)
                or info["CFBundleSupportedPlatforms"] != ["iPhoneOS"] or not z.getinfo(prefix + "main.jsbundle").file_size
                or not z.getinfo(prefix + info["CFBundleExecutable"]).file_size
                or prefix + "embedded.mobileprovision" in z.namelist()):
            raise ValueError("Unexpected iPhone package or build number")
    ipa = dest / f"AgentTether-iPhone-unsigned-{code}.ipa"
    shutil.copyfile(source, ipa)
    unsigned = mobile / f"mobile-android/AgentTether-Android-arm64-{code}-unsigned.apk"
    apk = dest / f"AgentTether-Android-arm64-{code}.apk"
    metadata = output("aapt", "dump", "badging", unsigned)
    if (f"package: name='com.agenttether.mobile' versionCode='{code}'" not in metadata
            or "native-code: 'arm64-v8a'" not in metadata or "application-debuggable" in metadata):
        raise ValueError("Unexpected Android package or build number")
    # apksigner reuses the store password for the key. A second file argument consumes a second line.
    password = "file:" + os.environ["AGENTTETHER_ANDROID_PASSWORD_FILE"]
    subprocess.run(["apksigner", "sign", "--ks", os.environ["AGENTTETHER_ANDROID_KEYSTORE"],
                    "--ks-key-alias", "agenttether", "--ks-pass", password,
                    "--v4-signing-enabled", "false", "--out", apk, unsigned], check=True)
    subprocess.run(["apksigner", "verify", "--verbose", apk], check=True)
    return [apk, ipa]


HUB_HOME = Path.home() / "Library/Application Support/AgentTetherHub"
DESKTOP_DIR = Path("frontend/public/desktop-releases")


def desktop_channel():
    key = Path(os.environ.get("AGENTTETHER_DESKTOP_RELEASE_KEY", HUB_HOME / "release-signing/desktop-release.key"))
    public = output("go", "run", "./cmd/agenttether-hub", "desktop-release", "public-key", "-key", key.resolve())
    if not re.fullmatch(r"[A-Za-z0-9_-]{43}", public):
        raise ValueError("Invalid desktop release public key")
    return key.resolve(), public


def sign_desktops(src, package, code, key):
    # Sign exactly the two executables shipped in the public ZIP.
    directory = src / DESKTOP_DIR
    directory.mkdir()
    with ZipFile(package) as bundle, tempfile.TemporaryDirectory() as tmp:
        for exe in ("AgentTether.exe", "AgentTether-arm64.exe"):
            binary = bundle.extract("AgentTether-Windows-Desktop/" + exe, tmp)
            subprocess.run(["go", "run", "./cmd/agenttether-hub", "desktop-release", "publish",
                            "-key", key, "-version", f"0.1.{code}", "-binary", binary, "-dir", directory],
                           cwd=src, check=True)
    for arch in ("amd64", "arm64"):
        manifest = json.loads((directory / f"windows-{arch}.json").read_text())
        binary = directory / (manifest["sha256"] + ".bin")
        if manifest["arch"] != arch or manifest["version"] != f"0.1.{code}" or digest(binary) != manifest["sha256"]:
            raise ValueError("Desktop update does not match its manifest")
    shutil.copyfile(src / "dist/AgentTether-Upgrade.exe", directory / "AgentTether-Upgrade.exe")
    shutil.copyfile(package, directory / "AgentTether-Windows.zip")
    for path in list(directory.glob("*.bin")) + [directory / "AgentTether-Upgrade.exe"]:
        path.with_suffix(path.suffix + ".gz").write_bytes(gzip.compress(path.read_bytes(), mtime=0))
    directory.chmod(0o755)
    for path in directory.iterdir():
        path.chmod(0o644)


def refresh_desktops(source, target):
    # A running Hub can mount this directory read-only. Publish the manifests
    # last and retain previous digests for downloads already in progress.
    target.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(dir=target) as tmp:
        for path in sorted(source.iterdir(), key=lambda item: item.suffix == ".json"):
            staged = Path(tmp) / path.name
            shutil.copy(path, staged)
            staged.replace(target / path.name)


def build(work, dest, revision, code, channel, previous):
    mobile = package_mobile(work, dest, code)
    src = work / "source"
    src.mkdir()
    archive = work / "source.tar"
    subprocess.run(["git", "archive", "-o", archive, revision], check=True)
    subprocess.run(["tar", "-xf", archive, "-C", src], check=True)
    version, ota, checkpoint = mobile_versions(src, previous)
    (src / OTA).write_text(f"{ota}\n")
    app = json.loads((src / APP).read_text())
    app["app"]["versionCode"] = code
    app["app"]["versionName"] = version
    (src / APP).write_text(json.dumps(app, indent=2) + "\n")
    if json.loads((src / "harmony/build-profile.json5").read_text())["app"]["signingConfigs"]:
        raise ValueError("Never publish a local signing configuration")
    project = dest / f"AgentTether-Harmony-{code}.zip"
    with ZipFile(project, "w", ZIP_DEFLATED) as bundle:
        for file in sorted((src / "harmony").rglob("*")):
            if file.is_file():
                bundle.write(file, file.relative_to(src))
        bundle.write(src / "LICENSE", "LICENSE")
    subprocess.run(["hvigorw", "--no-daemon", "-p", "product=default", "-p", "module=entry@default",
                    "-p", "buildMode=release", "assembleHap"], cwd=src / "harmony", check=True)
    hap = dest / f"AgentTether-harmony-{version}-{code}-unsigned.hap"
    shutil.copyfile(src / "harmony/entry/build/default/outputs/default/entry-default-unsigned.hap", hap)
    with ZipFile(hap) as z:
        actual = json.loads(z.read("module.json"))["app"]
        if (actual["debug"] or actual["versionCode"] != code or actual["versionName"] != version
                or actual["bundleName"] != app["app"]["bundleName"]):
            raise ValueError("HAP metadata does not match this build")

    key, public = channel
    subprocess.run(["bash", "scripts/package-desktops.sh", str(code), dest], cwd=src, check=True,
                   env=dict(os.environ, AGENTTETHER_DESKTOP_RELEASE_PUBLIC_KEY=public))
    sign_desktops(src, dest / f"AgentTether-Windows-{code}.zip", code, key)

    # Ship the tracked Docker build inputs so installation needs no private registry.
    context = work / "context.tar"
    subprocess.run(["git", "archive", "-o", context, revision, "Dockerfile", ".dockerignore",
                    "go.mod", "go.sum", "cmd", "internal", "frontend", OTA_SCRIPT, "scripts/Enable-Agent-Sessions.cmd",
                    f":(exclude){OTA}"], check=True)
    with tarfile.open(context, "a") as archive:
        archive.add(src / OTA, arcname=OTA)
        archive.add(src / DESKTOP_DIR, arcname=str(DESKTOP_DIR))
    hub = f"0.3.{code}"
    image = f"agenttether-beta-build:{code}"
    subprocess.run(["docker", "build", "--build-arg", f"AGENTTETHER_BUILD_VERSION={hub}", "-t", image, "."],
                   cwd=src, check=True)
    subprocess.run(["bash", "scripts/package-release.sh", image], cwd=src, check=True,
                   env=dict(os.environ, AGENTTETHER_BUILD_VERSION=hub, AGENTTETHER_BETA_CONTEXT=str(context)))
    shutil.move(src / "dist" / SETUP, dest / SETUP)
    with ZipFile(dest / SETUP) as setup:
        if (setup.read(f"AgentTether-Setup/{OTA}") != (src / OTA).read_bytes() or
                f'<meta name="agenttether-ota" content="{ota}">'.encode() not in
                setup.read("AgentTether-Setup/hub-native/web/index.html")):
            raise ValueError("Mismatched OTA versions in Hub installer")
        for path in (src / DESKTOP_DIR).iterdir():
            for folder in (str(DESKTOP_DIR), "hub-native/web/desktop-releases"):
                if setup.read(f"AgentTether-Setup/{folder}/{path.name}") != path.read_bytes():
                    raise ValueError(f"Missing or stale desktop update: {path.name}")
    desktops = [dest / f"AgentTether-{platform}-{code}.{ext}"
                for platform, ext in [("Windows", "zip"), ("macOS", "zip"), ("Linux", "deb")]]
    launcher = dest / f"AgentTether-Start-{code}.cmd"
    template = (src / "scripts/quick-start.cmd").read_text(encoding="ascii")
    launcher.write_bytes(template.replace("__SETUP_SHA256__", digest(dest / SETUP)).replace("\n", "\r\n").encode("ascii"))
    mac = dest / f"AgentTether-Start-macOS-{code}.zip"
    mac_start(src, dest / SETUP, mac)
    subprocess.run(["bash", "scripts/package-ubuntu.sh", str(code), dest], cwd=src, check=True)
    ubuntu = [dest / f"AgentTether-Start-Ubuntu-{arch}-{code}.deb" for arch in ("amd64", "arm64")]
    clients = desktops + mobile + [launcher, mac, *ubuntu]
    sums = dest / f"SHA256SUMS-{code}.txt"
    sums.write_text("".join(f"{digest(f)}  {f.name}\n" for f in [dest / SETUP, project, *clients, hap]))
    return [dest / SETUP, project, *clients, sums, hap], checkpoint


def upload(release_id, path):
    subprocess.run(["gh", "release", "upload", TAG, path], check=True)
    assets = api(f"releases/{release_id}/assets?per_page=100")
    item = next(a for a in assets if a["name"] == path.name)
    if (item["state"] != "uploaded" or item["size"] != path.stat().st_size or
            item.get("digest") != "sha256:" + digest(path)):
        raise ValueError(f"Remote checksum failed for {path.name}")
    return item["id"]


def rename(asset_id, name):
    api(f"releases/assets/{asset_id}", "-X", "PATCH", "-f", "name=" + name)


def publish(revision, code, files, checkpoint):
    rows = releases()
    previous = beta(rows)
    if next_build(rows, code) != code or api("commits/master")["sha"] != revision:
        raise ValueError("Another build or master update took precedence. Rebuild from master.")
    repo_url = output("gh", "repo", "view", "--json", "url", "-q", ".url")
    title = f"AgentTether {TAG} · build {code}"
    notes = f"""Rolling test build {code} from `{revision}`. This preview is replaced in place.

### Windows quick start · 一键启动本机 Hub + Worker

[AgentTether-Start-{code}.cmd]({repo_url}/releases/download/{TAG}/AgentTether-Start-{code}.cmd) · Windows x64 / ARM64. Run as a regular user. Downloads and verifies Setup, starts the loopback Hub, and prompts for a one-time Worker invitation. Keep the Hub window open. Unsigned beta. [中文说明]({repo_url}/blob/{revision}/README.zh-CN.md)

### macOS quick start · 一键启动本机 Hub + Worker

[AgentTether-Start-macOS-{code}.zip]({repo_url}/releases/download/{TAG}/AgentTether-Start-macOS-{code}.zip) · Apple silicon / Intel. Extract, double-click Start.command and keep Terminal open. The Worker pairs automatically with a private local Hub. No Docker required. Not notarized. For an existing Hub use the desktop client below.

### Ubuntu desktop quick start · 本机 Hub + Worker

[AMD64]({repo_url}/releases/download/{TAG}/AgentTether-Start-Ubuntu-amd64-{code}.deb) · [ARM64]({repo_url}/releases/download/{TAG}/AgentTether-Start-Ubuntu-arm64-{code}.deb). Install the matching DEB with apt and open **AgentTether Local** from Applications. Keep the terminal open. Requires an unlocked desktop keyring. Local access only.

### Desktop and mobile clients

Connect to a trusted HTTPS Hub. The desktop downloads open the console in a dedicated window.

| Platform | File | Installation |
| --- | --- | --- |
| Windows | AgentTether-Windows-{code}.zip | Extract, set hub-url.txt, then run the x64 or ARM64 EXE with WebView2 installed. No Authenticode signature. |
| macOS 13+ | AgentTether-macOS-{code}.zip | Universal app for Apple silicon and Intel. Ad hoc signed, not notarized. Gatekeeper may block it. |
| Linux | AgentTether-Linux-{code}.deb | Debian/Ubuntu with WebKitGTK 4.1. Run `sudo apt install ./AgentTether-Linux-{code}.deb`. |
| Android ARM64 | AgentTether-Android-arm64-{code}.apk | Signed with the project beta key. Download and confirm installation on the device. |
| iPhone | AgentTether-iPhone-unsigned-{code}.ipa | Device build requiring Apple signing and provisioning. No direct install. |
| HarmonyOS NEXT | {files[-1].name} | Unsigned HAP. See the DevEco project below. |

### Hub, Worker and HarmonyOS development

* **AgentTether-Setup.zip** includes Hub and Worker binaries, the web console and Docker build inputs. Extract the ZIP, start Docker, then use Install-Local-Hub.command on macOS or Install-Local-Hub.cmd on Windows with WSL. Linux users can run `bash ./Install-Local-Hub.command`. Native binaries are for testing and are not distribution-signed.
* **AgentTether-Harmony-{code}.zip** is the HarmonyOS project with versionCode {code}. Open it in DevEco Studio, configure your own signing profile, then build and run. Keep the same signing identity for upgrades.
* **{files[-1].name}** requires signing before installation. It cannot be installed directly on a phone. For immediate mobile access, pair a phone browser from the private console.
* Check downloads against **SHA256SUMS-{code}.txt**. [Setup guide]({repo_url}/blob/{revision}/README.md) · [中文说明]({repo_url}/blob/{revision}/README.zh-CN.md)"""
    notes += "\n\n" + checkpoint
    if previous is None:
        previous = api("releases", "-X", "POST", "-f", "tag_name=" + TAG, "-f", "target_commitish=" + revision,
                       "-f", "name=" + title, "-F", "prerelease=true", "-F", "draft=true")
    rid = previous["id"]
    old = {a["name"]: a["id"] for a in previous["assets"]}
    setup, *extras, hap = files
    staged = setup.with_name(f"AgentTether-Setup-new-{code}.zip")
    setup.rename(staged)
    try:
        pending = upload(rid, staged)
    finally:
        staged.rename(setup)
    for asset in extras:
        upload(rid, asset)
    if not previous["draft"]:
        tag_ref = f"git/refs/tags/{TAG}"
        if api(f"git/ref/tags/{TAG}")["object"]["sha"] != revision:
            api(tag_ref, "-X", "PATCH", "-f", "sha=" + revision, "-F", "force=true")
    if SETUP in old:
        rename(old[SETUP], f"AgentTether-Setup-old-{code}.zip")
    try:
        rename(pending, SETUP)
    except Exception:
        if SETUP in old:
            rename(old[SETUP], SETUP)
        raise
    # The client discovers the new build only after the other uploads succeed.
    upload(rid, hap)
    release = api(f"releases/{rid}", "-X", "PATCH", "-f", "name=" + title, "-f", "body=" + notes,
                  "-f", "target_commitish=" + revision, "-F", "draft=false", "-F", "prerelease=true",
                  "-f", "make_latest=false")
    for name, asset_id in old.items():
        if name == SETUP or HAP.fullmatch(name) or EXTRA.fullmatch(name):
            api(f"releases/assets/{asset_id}", "-X", "DELETE")
    print(release["html_url"])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--publish", action="store_true", help="Publish the checked-out remote master build")
    parser.add_argument("--mobile-run", type=int, help="Reuse an Actions run from this master revision")
    args = parser.parse_args()
    os.chdir(ROOT)
    dist = ROOT / "dist"
    dist.mkdir(exist_ok=True)
    with (dist / ".beta.lock").open("w") as lock, tempfile.TemporaryDirectory(dir=dist) as work:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        revision = output("git", "rev-parse", "HEAD")
        if output("git", "status", "--porcelain"):
            raise ValueError("Commit changes before building")
        if args.publish and (output("git", "branch", "--show-current") != "master" or
                             api("commits/master")["sha"] != revision):
            raise ValueError("Publish only from the current remote master")
        rows = releases()
        previous = beta(rows)
        code = next_build(rows, json.loads((ROOT / APP).read_text())["app"]["versionCode"])
        dest = dist / f"beta-{code}"
        dest.mkdir(exist_ok=True)
        channel = desktop_channel()
        mobile_build(Path(work), revision, code, args.mobile_run)
        files, checkpoint = build(Path(work), dest, revision, code, channel, previous)
        print(dest)
        if args.publish:
            publish(revision, code, files, checkpoint)
            target = Path(os.environ.get("AGENTTETHER_DESKTOP_RELEASES", HUB_HOME / "desktop-releases"))
            refresh_desktops(Path(work) / "source" / DESKTOP_DIR, target)
            print(f"Windows desktop updates published to {target}")


if __name__ == "__main__":
    main()
