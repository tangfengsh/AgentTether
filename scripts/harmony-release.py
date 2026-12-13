#!/usr/bin/env python3
"""Build a signed HarmonyOS update and publish it to the two Hub release directories."""

import argparse
import fcntl
import hashlib
import ipaddress
import json
import os
import re
import secrets
import shutil
import subprocess
import tempfile
from contextlib import ExitStack
from http.client import HTTPException
from pathlib import Path
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener
from zipfile import ZipFile


PROJECT = Path(__file__).resolve().parents[1] / "harmony"
BUNDLE = "com.agenttether.harmony"
ROUTE = "/v1/app/harmony-releases/"
RELEASE_ID = re.compile(r"[A-Za-z0-9_-]{43}")
VERSION = re.compile(r"(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)")


def run_tool(args, *, cwd=None, env=None, sensitive=False):
    output = subprocess.run(args, cwd=cwd, env=env, capture_output=True, check=False)
    if output.returncode:
        details = "" if sensitive else "\n" + (output.stdout + output.stderr).decode(errors="replace")[-4000:]
        raise ValueError(f"{Path(args[0]).name} failed (exit {output.returncode}){details}")
    return output.stdout


def check_profile(path):
    data = run_tool(["openssl", "cms", "-verify", "-inform", "DER", "-in", path, "-noverify"], sensitive=True)
    profile = json.loads(data)
    bundle = profile["bundle-info"]
    if (profile["type"] != "release" or profile["app-distribution-type"] != "internaltesting"
            or bundle["bundle-name"] != BUNDLE):
        raise ValueError("Use a Huawei designated-device release profile for com.agenttether.harmony")


def build_hap(work, toolchain, java_home, version):
    project = work / "harmony"
    shutil.copytree(PROJECT, project, ignore=shutil.ignore_patterns("build", ".hvigor", "oh_modules"))
    env = os.environ.copy()
    env["JAVA_HOME"] = str(java_home)
    env["PATH"] = str(java_home / "bin") + os.pathsep + env["PATH"]
    run_tool([toolchain / "bin/hvigorw", "--no-daemon", "-p", "product=default",
              "-p", "module=entry@default", "-p", "buildMode=release", "assembleHap"], cwd=project, env=env)
    hap = project / "entry/build/default/outputs/default/entry-default-unsigned.hap"
    with ZipFile(hap) as archive:
        metadata = json.loads(archive.read("module.json"))
    app = metadata["app"]
    if (app["bundleName"] != BUNDLE or app["debug"] is not False or app["versionName"] != version
            or not isinstance(app["versionCode"], int) or app["versionCode"] <= 0):
        raise ValueError("The built HAP must be a Release build matching the requested version")
    return hap, metadata


def sign_hap(work, hap, config, java, toolchain):
    profile = Path(config["profile"])
    signed = work / "entry.hap"
    embedded = work / "embedded-profile.p7b"
    tool = [java, "-jar", toolchain / "sdk/default/openharmony/toolchains/lib/hap-sign-tool.jar"]
    run_tool([*tool, "sign-app", "-mode", "localSign", "-signAlg", "SHA256withECDSA",
              "-appCertFile", config["certificate_chain"], "-profileFile", profile,
              "-keystoreFile", config["keystore"], "-keyAlias", config["key_alias"],
              "-keyPwd", os.environ["HARMONY_KEY_PASSWORD"],
              "-keystorePwd", os.environ["HARMONY_STORE_PASSWORD"],
              "-inFile", hap, "-outFile", signed], sensitive=True)
    run_tool([*tool, "verify-app", "-inFile", signed, "-outProfile", embedded,
              "-outCertChain", work / "verified-chain.cer"], sensitive=True)
    if embedded.read_bytes() != profile.read_bytes():
        raise ValueError("The verified HAP must embed the configured release profile")
    return signed


def manifest_for(origin, release_id, metadata, product, digest):
    app, module = metadata["app"], metadata["module"]
    base = origin + ROUTE + release_id + "/"
    return {"app": {
        "bundleName": app["bundleName"], "bundleType": app["bundleType"],
        "versionCode": app["versionCode"], "versionName": app["versionName"], "label": "AgentTether",
        "deployDomain": urlsplit(origin).hostname,
        "icons": {"normal": base + "icon.png", "large": base + "icon-large.png"},
        "minAPIVersion": product["compatibleSdkVersion"], "targetAPIVersion": product["targetSdkVersion"],
        "modules": [{"name": module["name"], "type": module["type"], "deviceTypes": module["deviceTypes"],
                     "packageUrl": base + "entry.hap", "packageHash": digest}],
    }}


def sign_manifest(work, target, manifest, config, java):
    source = work / "unsigned-manifest.json5"
    source.write_text(json.dumps(manifest, ensure_ascii=False), encoding="utf-8")
    tool = [java, "-jar", config["manifest_sign_tool"]]
    key = ["-keystore", config["keystore"], "-keystorepasswd", os.environ["HARMONY_STORE_PASSWORD"]]
    run_tool([*tool, "-operation", "sign", "-mode", "localjks", "-inputFile", source, "-outputFile", target,
              *key, "-keyaliaspasswd", os.environ["HARMONY_KEY_PASSWORD"],
              "-privatekey", config["key_alias"]], sensitive=True)
    signed = json.loads(target.read_text(encoding="utf-8"))
    if signed.get("app") != manifest["app"] or not signed.get("sign"):
        raise ValueError("The signed manifest does not match the requested release")
    run_tool([*tool, "-operation", "verify", "-inputFile", target, *key], sensitive=True)


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def verify_downloads(origin, folder):
    opener = build_opener(NoRedirect())
    for name in ("manifest.json5", "entry.hap", "icon.png", "icon-large.png"):
        address = origin + ROUTE + folder.name + "/" + name
        local = (folder / name).read_bytes()
        try:
            with opener.open(Request(address, method="HEAD"), timeout=15) as response:
                if response.status != 200 or response.headers.get("Content-Length") != str(len(local)):
                    raise ValueError("unexpected HEAD response")
            with opener.open(Request(address, headers={"Range": "bytes=0-0"}), timeout=15) as response:
                if (response.status != 206 or response.headers.get("Content-Range") != f"bytes 0-0/{len(local)}"
                        or response.read(2) != local[:1]):
                    raise ValueError("unexpected Range response")
            with opener.open(address, timeout=30) as response:
                if response.status != 200 or response.read(len(local) + 1) != local:
                    raise ValueError("download does not match the signed release")
        except (HTTPException, OSError, ValueError) as error:
            raise ValueError(f"{origin} failed the download check for {name}: {error}") from None


def release_targets(raw_hubs):
    targets = []
    for hub in raw_hubs:
        origin = hub["origin"]
        parsed = urlsplit(origin)
        if (parsed.scheme != "https" or not parsed.hostname or parsed.username is not None
                or parsed.path or parsed.query or parsed.fragment or origin != "https://" + parsed.netloc
                or not re.fullmatch(r"[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?", parsed.hostname)
                or "." not in parsed.hostname or parsed.port == 0):
            raise ValueError("Configure each Hub's exact HTTPS phone origin")
        try:
            ipaddress.ip_address(parsed.hostname)
        except ValueError:
            pass
        else:
            raise ValueError("A HarmonyOS download origin needs a domain name")
        directory = Path(hub["directory"])
        if not directory.is_absolute() or not directory.is_dir():
            raise ValueError(f"{origin} requires its existing, writable Hub release directory")
        root = directory.resolve()
        if any(origin == existing_origin or root.samefile(existing_root) for existing_origin, existing_root in targets):
            raise ValueError("Each Hub needs its own origin and release directory")
        targets.append((origin, root))
    if len(targets) != 2:
        raise ValueError("Configure both the primary and standby Hub")
    return sorted(targets, key=lambda target: str(target[1]))


def replace_latest(root, contents):
    pointer = root / "latest"
    if contents is None:
        pointer.unlink()
        return
    with tempfile.NamedTemporaryFile(dir=root, prefix=".latest-", delete=False) as temporary:
        path = Path(temporary.name)
        try:
            temporary.write(contents)
            temporary.flush()
            os.fsync(temporary.fileno())
            path.chmod(0o644)
            temporary.close()
            os.replace(path, pointer)
        finally:
            path.unlink(missing_ok=True)


def previous_release(root, version_code, version, digest):
    try:
        previous = (root / "latest").read_bytes()
    except FileNotFoundError:
        return None, None
    release_id = previous.decode().strip()
    if not RELEASE_ID.fullmatch(release_id):
        raise ValueError("Invalid latest pointer in a Hub release directory")
    folder = root / release_id
    app = json.loads((folder / "manifest.json5").read_text(encoding="utf-8"))["app"]
    if app["versionCode"] > version_code:
        raise ValueError("The Hub already offers a higher HarmonyOS version code")
    if app["versionCode"] == version_code:
        if app["versionName"] != version or app["modules"][0]["packageHash"] != digest:
            raise ValueError("The HarmonyOS version code is already published for a different payload")
        return previous, folder
    return previous, None


def publish(work, targets, signed, metadata, product, config, java):
    app = metadata["app"]
    digest = hashlib.sha256(signed.read_bytes()).hexdigest()
    staged = []
    with ExitStack() as stack:
        for _, root in targets:
            lock = stack.enter_context((root / ".publish.lock").open("a"))
            fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        for origin, root in targets:
            previous, existing = previous_release(root, app["versionCode"], app["versionName"], digest)
            if existing is not None:
                verify_downloads(origin, existing)
                continue
            release_id = secrets.token_urlsafe(32)
            folder = root / release_id
            with tempfile.TemporaryDirectory(dir=root, prefix=".stage-") as staging:
                stage = Path(staging) / "release"
                stage.mkdir(mode=0o755)
                manifest = manifest_for(origin, release_id, metadata, product, digest)
                sign_manifest(work, stage / "manifest.json5", manifest, config, java)
                shutil.copyfile(signed, stage / "entry.hap")
                for name, size in (("icon.png", "256"), ("icon-large.png", "512")):
                    run_tool(["sips", "-s", "format", "png", "-z", size, size,
                              PROJECT / "AppScope/resources/base/media/app_icon.svg", "--out", stage / name])
                stage.chmod(0o755)
                for asset in stage.iterdir():
                    asset.chmod(0o644)
                os.rename(stage, folder)
            verify_downloads(origin, folder)
            staged.append((root, previous, (release_id + "\n").encode()))
        activated = []
        try:
            for root, previous, pointer in staged:
                replace_latest(root, pointer)
                activated.append((root, previous))
        except BaseException:
            for root, previous in reversed(activated):
                replace_latest(root, previous)
            raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--version", required=True)
    args = parser.parse_args()
    if not VERSION.fullmatch(args.version):
        parser.error("version must use X.Y.Z")
    try:
        config_path = Path(os.environ["AGENTTETHER_HARMONY_RELEASE_CONFIG"])
        config = json.loads(config_path.read_text(encoding="utf-8"))
        targets = release_targets(config["hubs"])
        check_profile(Path(config["profile"]))
        if not os.environ.get("HARMONY_KEY_PASSWORD") or not os.environ.get("HARMONY_STORE_PASSWORD"):
            raise ValueError("Configure the two HarmonyOS signing passwords")
        app = json.loads((PROJECT / "AppScope/app.json5").read_text(encoding="utf-8"))["app"]
        if app["versionName"] != args.version:
            raise ValueError("The requested version differs from AppScope/app.json5")
        build_profile = json.loads((PROJECT / "build-profile.json5").read_text(encoding="utf-8"))
        product = next(p for p in build_profile["app"]["products"] if p["name"] == "default")
        toolchain, java_home = Path(config["toolchain"]), Path(config["java_home"])
        java = java_home / "bin/java"
        with tempfile.TemporaryDirectory(prefix="agenttether-harmony-") as directory:
            work = Path(directory)
            unsigned, metadata = build_hap(work, toolchain, java_home, args.version)
            signed = sign_hap(work, unsigned, config, java, toolchain)
            publish(work, targets, signed, metadata, product, config, java)
        print(f"Published HarmonyOS v{args.version} ({metadata['app']['versionCode']}) on both Hubs")
    except (KeyError, OSError, ValueError) as error:
        parser.exit(1, f"HarmonyOS release failed: {error}\n")


if __name__ == "__main__":
    main()
