import importlib.util
import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


spec = importlib.util.spec_from_file_location(
    "harmony_release", Path(__file__).resolve().parents[1] / "harmony-release.py"
)
release = importlib.util.module_from_spec(spec)
spec.loader.exec_module(release)


class PublishTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory()
        self.addCleanup(temporary.cleanup)
        self.work = Path(temporary.name)
        self.targets = []
        self.previous = {}
        for role in ("primary", "standby"):
            directory = self.work / role
            identifier = role[0] * 43
            folder = directory / identifier
            folder.mkdir(parents=True)
            (directory / "latest").write_text(identifier + "\n")
            (folder / "manifest.json5").write_text(
                json.dumps({"app": {"versionCode": 104, "versionName": "0.1.4"}})
            )
            self.targets.append((f"https://{role}.example.test", directory))
            self.previous[directory] = directory.joinpath("latest").read_bytes()
        self.hap = self.work / "entry.hap"
        self.hap.write_bytes(b"test-payload")
        self.metadata = {
            "app": {"bundleName": release.BUNDLE, "bundleType": "app", "versionCode": 105, "versionName": "0.1.5"},
            "module": {"name": "entry", "type": "entry", "deviceTypes": ["phone"]},
        }
        self.product = {"compatibleSdkVersion": "5.0.0(12)", "targetSdkVersion": "5.0.0(12)"}

    def run_publish(self, verify):
        def sign_manifest(work, target, manifest, config, java):
            target.write_text(json.dumps(manifest | {"sign": "fixture"}))

        def make_icon(args):
            args[-1].write_bytes(b"fixture")

        with patch.object(release, "sign_manifest", sign_manifest), patch.object(
            release, "run_tool", make_icon
        ), patch.object(release, "verify_downloads", verify):
            release.publish(self.work, self.targets, self.hap, self.metadata, self.product, {}, "java")

    def assert_previous(self):
        for directory, previous in self.previous.items():
            self.assertEqual((directory / "latest").read_bytes(), previous)
            self.assertTrue((directory / previous.decode().strip() / "manifest.json5").is_file())

    def test_origin_specific_manifests_before_either_activation(self):
        checked = []

        def verify(origin, folder):
            self.assert_previous()
            app = json.loads((folder / "manifest.json5").read_text())["app"]
            self.assertEqual((app["versionName"], app["versionCode"]), ("0.1.5", 105))
            self.assertEqual(app["modules"][0]["packageUrl"], origin + release.ROUTE + folder.name + "/entry.hap")
            checked.append((folder.parent, folder.name))

        self.run_publish(verify)
        self.assertEqual(len(checked), 2)
        for root, identifier in checked:
            self.assertEqual((root / "latest").read_text().strip(), identifier)
            self.assertTrue((root / self.previous[root].decode().strip() / "manifest.json5").is_file())

    def test_second_hub_download_failure_leaves_both_versions_in_place(self):
        def verify(origin, folder):
            if folder.parent.name == "standby":
                raise ValueError("download failed")

        with self.assertRaisesRegex(ValueError, "download failed"):
            self.run_publish(verify)
        self.assert_previous()

    def test_second_pointer_failure_restores_first_pointer(self):
        original_replace = release.replace_latest

        def replace(root, contents):
            if root.name == "standby":
                raise OSError("activation failed")
            original_replace(root, contents)

        with patch.object(release, "replace_latest", replace), self.assertRaisesRegex(OSError, "activation failed"):
            self.run_publish(lambda origin, folder: None)
        self.assert_previous()


if __name__ == "__main__":
    unittest.main()
