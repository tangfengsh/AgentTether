import gzip
import hashlib
import importlib.util
import json
from pathlib import Path
import plistlib
import tempfile
from zipfile import ZipFile
import unittest
from unittest.mock import patch

spec = importlib.util.spec_from_file_location("publisher", Path(__file__).resolve().parents[1] / "publish-beta.py")
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)


def previous():
    names = ["AgentTether-Setup.zip", "AgentTether-Harmony-110.zip", "SHA256SUMS-110.txt",
             "AgentTether-harmony-0.1.9-110-unsigned.hap", "unrelated.txt"]
    return dict(id=41, tag_name=publisher.TAG, name="AgentTether v0.1.0-beta · build 110",
                prerelease=True, draft=False, assets=[dict(name=n, state="uploaded", id=i)
                                                       for i, n in enumerate(names)])


class BetaTests(unittest.TestCase):
    def test_harmony_and_ota_have_independent_release_numbers(self):
        with tempfile.TemporaryDirectory() as folder:
            src = Path(folder)
            app = src / publisher.APP
            ota = src / publisher.OTA
            shell = src / "harmony/Index.ets"
            ui = src / "frontend/src/App.tsx"
            app.parent.mkdir(parents=True)
            ui.parent.mkdir(parents=True)
            manifest = {"app": {"versionName": "1.0.0", "versionCode": 147, "bundleName": "test"}}
            app.write_text(json.dumps(manifest))
            ota.write_text("1")
            shell.write_text("shell")
            ui.write_text("ui")
            version, serial, checkpoint = publisher.mobile_versions(src, previous())
            self.assertEqual((version, serial), ("1.0.0", 1))
            prior = {"body": "release notes\n" + checkpoint}
            manifest["app"]["versionCode"] += 1
            app.write_text(json.dumps(manifest))
            (ui.parent / "App.test.ts").write_text("test")
            self.assertEqual(publisher.mobile_versions(src, prior), (version, serial, checkpoint))
            ui.write_text("new ui")
            web_release = publisher.mobile_versions(src, prior)
            self.assertEqual(web_release[:2], ("1.0.0", 2))
            self.assertEqual(publisher.mobile_versions(src, prior), web_release)
            prior["body"] = web_release[2]
            shell.write_text("new shell")
            native_release = publisher.mobile_versions(src, prior)
            self.assertEqual(native_release[:2], ("1.0.1", 2))
            prior["body"] = native_release[2]
            self.assertEqual(publisher.mobile_versions(src, prior), native_release)
            manifest["app"]["versionName"] = "1.1.0"
            app.write_text(json.dumps(manifest))
            self.assertEqual(publisher.mobile_versions(src, prior)[:2], ("1.1.0", 2))
            ota.write_text("0")
            with self.assertRaises(ValueError):
                publisher.mobile_versions(src, prior)

    def test_increment_and_channel_boundaries(self):
        self.assertEqual(publisher.next_build([], 110), 110)
        row = previous()
        self.assertEqual(publisher.next_build([row], 110), 111)
        row["assets"] = []
        self.assertEqual(publisher.next_build([row], 110), 111)
        row["assets"].append(dict(name="AgentTether-Setup-new-111.zip", state="uploaded"))
        self.assertEqual(publisher.next_build([row], 110), 112)
        row["immutable"] = True
        with self.assertRaises(ValueError):
            publisher.beta([row])
        row["tag_name"] = "unrelated"
        self.assertEqual(publisher.next_build([row], 110), 110)

    def test_client_assets_reserve_build_numbers(self):
        for asset in ["Windows-125.zip", "macOS-125.zip", "Start-macOS-125.zip", "Linux-125.deb",
                      "Start-Ubuntu-amd64-125.deb", "Start-Ubuntu-arm64-125.deb",
                      "Android-arm64-125.apk", "iPhone-unsigned-125.ipa"]:
            row = previous()
            row["assets"].append(dict(name="AgentTether-" + asset, state="uploaded"))
            self.assertEqual(publisher.next_build([row], 110), 126)
        self.assertIsNone(publisher.EXTRA.fullmatch("AgentTether-Linux-125.zip"))
        self.assertIsNone(publisher.EXTRA.fullmatch("AgentTether-iPhone-125.ipa"))

    def test_mac_start_bundles_only_local_runtime(self):
        with tempfile.TemporaryDirectory() as folder:
            setup = Path(folder) / "setup.zip"
            target = Path(folder) / "start.zip"
            paths = ["hub-native/web/index.html", "hub-native/AgentTether-Windows-x64.zip"]
            for arch in ("arm64", "amd64"):
                paths.extend([f"workers/agenttether-worker-darwin-{arch}",
                              f"hub-native/agenttether-hub-darwin-{arch}"])
            with ZipFile(setup, "w") as archive:
                for name in paths + ["hub.env", "workers/unrelated.exe"]:
                    archive.writestr("AgentTether-Setup/" + name, name)
            publisher.mac_start(publisher.ROOT, setup, target)
            with ZipFile(target) as archive:
                self.assertCountEqual(archive.namelist(), ["AgentTether-Start/" + name
                                      for name in paths + ["Start.command", "LICENSE"]])
                self.assertTrue(archive.getinfo("AgentTether-Start/Start.command").external_attr >> 16 & 0o100)
            with ZipFile(setup, "w") as archive:
                archive.writestr("AgentTether-Setup/hub-native/web/index.html", "")
            with self.assertRaisesRegex(ValueError, "Missing Mac startup files"):
                publisher.mac_start(publisher.ROOT, setup, target)

    def test_single_password_file_and_matching_mobile_build(self):
        with tempfile.TemporaryDirectory() as folder, patch.dict(publisher.os.environ, {
                "AGENTTETHER_ANDROID_KEYSTORE": "test.p12",
                "AGENTTETHER_ANDROID_PASSWORD_FILE": "password-file"}), patch.object(
                publisher.subprocess, "run") as cmd, patch.object(publisher, "output") as aapt:
            root = Path(folder)
            ios = root / "mobile/mobile-ios"
            ios.mkdir(parents=True)
            with ZipFile(ios / "AgentTether-iPhone-111-unsigned.ipa", "w") as ipa:
                prefix = "Payload/AgentTether.app/"
                ipa.writestr(prefix + "Info.plist", plistlib.dumps(dict(
                    CFBundleIdentifier="com.agenttether.mobile", CFBundleVersion="111",
                    CFBundleSupportedPlatforms=["iPhoneOS"], CFBundleExecutable="AgentTether")))
                ipa.writestr(prefix + "main.jsbundle", b"bundle")
                ipa.writestr(prefix + "AgentTether", b"executable")
            aapt.return_value = "package: name='com.agenttether.mobile' versionCode='110'\nnative-code: 'arm64-v8a'"
            with self.assertRaises(ValueError):
                publisher.package_mobile(root, root, 111)
            cmd.assert_not_called()
            aapt.return_value = aapt.return_value.replace("110", "111")
            publisher.package_mobile(root, root, 111)
            sign, verify = [call.args[0] for call in cmd.call_args_list]
            self.assertEqual(sign.count("file:password-file"), 1)
            self.assertNotIn("--key-pass", sign)
            self.assertEqual(verify[:2], ["apksigner", "verify"])

    def test_wrong_mobile_source_never_reaches_signer(self):
        run = dict(head_sha="new", path=".github/workflows/mobile.yml",
                   event="workflow_dispatch", head_branch="master")
        with patch.object(publisher, "api", return_value=run), patch.object(publisher.subprocess, "run") as cmd:
            for change in [dict(head_sha="old"), dict(path="other.yml"), dict(event="pull_request"),
                           dict(head_branch="other")]:
                with patch.dict(run, change), self.assertRaises(ValueError):
                    publisher.mobile_build(Path("work"), "new", 111, 1)
            cmd.assert_not_called()

    def test_desktop_channel_uses_zip_payload_and_refreshes_manifests_last(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            src, target = root / "src", root / "hub"
            (src / publisher.DESKTOP_DIR).parent.mkdir(parents=True)
            (src / "dist").mkdir()
            (src / "dist/AgentTether-Upgrade.exe").write_bytes(b"repair")
            key = root / "desktop.key"
            key.write_bytes(b"never serve this")
            package = root / "client.zip"
            with ZipFile(package, "w") as archive:
                archive.writestr("AgentTether-Windows-Desktop/AgentTether.exe", b"amd64")
                archive.writestr("AgentTether-Windows-Desktop/AgentTether-arm64.exe", b"arm64")

            def sign(args, cwd, check):
                self.assertTrue(check)
                self.assertEqual(cwd, src)
                self.assertEqual(args[args.index("-key") + 1], key)
                data = Path(args[args.index("-binary") + 1]).read_bytes()
                directory = args[args.index("-dir") + 1]
                digest = hashlib.sha256(data).hexdigest()
                (directory / (digest + ".bin")).write_bytes(data)
                (directory / f"windows-{data.decode()}.json").write_text(json.dumps(dict(
                    version=args[args.index("-version") + 1], arch=data.decode(), sha256=digest)))

            with patch.object(publisher.subprocess, "run", side_effect=sign):
                publisher.sign_desktops(src, package, 140, key)
            source = src / publisher.DESKTOP_DIR
            target.mkdir()
            (target / "old.bin").write_bytes(b"active download")
            (target / "windows-amd64.json").write_text("previous")
            replace = Path.replace

            def install(staged, destination):
                if destination.suffix == ".json":
                    for item in source.iterdir():
                        if item.suffix != ".json":
                            self.assertEqual((target / item.name).read_bytes(), item.read_bytes())
                return replace(staged, destination)

            with patch.object(Path, "replace", install):
                publisher.refresh_desktops(source, target)
            self.assertEqual((target / "old.bin").read_bytes(), b"active download")
            self.assertEqual((target / "AgentTether-Windows.zip").read_bytes(), package.read_bytes())
            self.assertFalse((target / key.name).exists())
            for arch in ("amd64", "arm64"):
                item = json.loads((target / f"windows-{arch}.json").read_text())
                self.assertEqual(item["version"], "0.1.140")
                self.assertEqual(gzip.decompress((target / (item["sha256"] + ".bin.gz")).read_bytes()), arch.encode())

    def test_rollover_reuses_release_and_preserves_unrelated_assets(self):
        calls = []
        def api(path, *args):
            calls.append((path, args))
            if path == "commits/master":
                return {"sha": "new"}
            if path.startswith("git/ref/"):
                return {"object": {"sha": "old"}}
            if path == "releases/41":
                return {"html_url": "test release"}
            self.assertNotEqual(path, "releases")

        row = previous()
        row["assets"].append(dict(name="AgentTether-Android-arm64-110.apk", state="uploaded", id=5))
        with tempfile.TemporaryDirectory() as folder, patch.object(publisher, "api", api), \
             patch.object(publisher, "releases", return_value=[row]), \
             patch.object(publisher, "output", return_value="https://github.com/user/repo"), \
             patch.object(publisher, "upload", return_value=12) as upload:
            files = [Path(folder) / n for n in ["AgentTether-Setup.zip", "project", "windows", "mac", "linux", "apk", "ipa", "sums", "new.hap"]]
            files[0].touch()
            publisher.publish("new", 111, files, "test checkpoint")
            self.assertEqual(upload.call_count, len(files))
            self.assertEqual([c.args[1] for c in upload.call_args_list[1:]], files[1:])
            self.assertEqual(upload.call_args.args, (41, files[-1]))
            self.assertTrue(files[0].exists())
            deleted = [p for p, args in calls if "DELETE" in args]
            self.assertEqual(deleted, [f"releases/assets/{i}" for i in [0, 1, 2, 3, 5]])
            self.assertTrue(any(p == "git/refs/tags/" + publisher.TAG for p, _ in calls))
            self.assertTrue(any(p == "releases/41" for p, _ in calls))
            self.assertTrue(any(arg.startswith("body=") and arg.endswith("test checkpoint")
                                for p, args in calls if p == "releases/41" for arg in args))
