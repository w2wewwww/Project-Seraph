"""Regression checks using the user's real APK inputs; no game fixtures in source."""
from __future__ import annotations

import argparse
import struct
import unittest
import zipfile
from pathlib import Path

from axml import (ANDROID_URI, BOOLEAN, STRING, NONE, Chunk, Manifest,
                  NOTIFICATION_ACTIVITY_METADATA, CLONE_LAUNCHER_ACTIVITY)


def elements(manifest: Manifest) -> list[dict]:
    result, stack = [], []
    for chunk in manifest.chunks:
        if chunk.kind == 0x102:
            _, name, attributes, _ = manifest.start(chunk)
            tag = manifest.strings[name]
            values = {}
            for attribute in attributes:
                namespace = manifest.strings[attribute.namespace] if attribute.namespace != 0xFFFFFFFF else ""
                value = manifest.strings[attribute.data] if attribute.data_type == STRING else attribute.data
                values[(namespace, manifest.strings[attribute.name])] = (attribute.data_type, value)
            result.append({"tag": tag, "parents": tuple(stack), "attributes": values})
            stack.append(tag)
        elif chunk.kind == 0x103:
            name = manifest.strings[struct.unpack_from("<I", chunk.data, 20)[0]]
            if not stack or stack.pop() != name:
                raise AssertionError("Manifest element nesting differs")
    if stack:
        raise AssertionError("Manifest elements are unbalanced")
    return result


def attribute(node: dict, name: str, namespace: str = ANDROID_URI):
    value = node["attributes"].get((namespace, name))
    return value[1] if value is not None else None


class ManifestTests(unittest.TestCase):
    input_root: Path

    @classmethod
    def setUpClass(cls):
        if not hasattr(cls, 'input_root'):
            raise unittest.SkipTest('Original APK fixtures are external; run this file with --inputs to enable these checks')

    def source(self, name: str = "base.apk") -> Manifest:
        with zipfile.ZipFile(self.input_root / name) as archive:
            return Manifest(archive.read("AndroidManifest.xml"))

    def changed(self, network: bool = False, name: str = "base.apk") -> Manifest:
        manifest = self.source(name)
        manifest.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", network, name == "base.apk")
        return Manifest(manifest.encode())

    def test_original_roundtrip_preserves_attributes_and_structure(self):
        for name in ("base.apk", "split_config.arm64_v8a.apk", "split_android_assetpack.apk"):
            with self.subTest(apk=name):
                original = self.source(name)
                self.assertEqual(elements(original), elements(Manifest(original.encode())))
                self.assertEqual(original.style_offsets, Manifest(original.encode()).style_offsets)
                self.assertEqual(original.styles, Manifest(original.encode()).styles)

    def test_all_splits_change_only_package_identity(self):
        for name in ("base.apk", "split_config.arm64_v8a.apk", "split_android_assetpack.apk"):
            with self.subTest(apk=name):
                original, changed = elements(self.source(name)), elements(self.changed(name=name))
                self.assertEqual(attribute(changed[0], "package", ""), "com.heavenburnsred.seraph")
                for key in ("versionCode", "versionName", "requiredSplitTypes", "splitTypes"):
                    self.assertEqual(attribute(original[0], key), attribute(changed[0], key))
                self.assertEqual(attribute(original[0], "split", ""), attribute(changed[0], "split", ""))

    def test_diagnostic_mode_has_no_internet_permission(self):
        nodes = elements(self.changed())
        self.assertFalse(any(node["tag"] == "uses-permission" and attribute(node, "name") == "android.permission.INTERNET" for node in nodes))
        application = next(node for node in nodes if node["tag"] == "application")
        self.assertEqual(attribute(application, "label"), "Seraph 离线测试")
        self.assertEqual(attribute(application, "extractNativeLibs"), 0)

    def test_network_manifest_retains_permission_and_android_resource_id(self):
        changed = self.changed(network=True)
        nodes = elements(changed)
        self.assertTrue(any(node["tag"] == "uses-permission" and attribute(node, "name") == "android.permission.INTERNET" for node in nodes))
        application = next(node for node in nodes if node["tag"] == "application")
        self.assertEqual(application["attributes"][(ANDROID_URI, "usesCleartextTraffic")], (BOOLEAN, 0xFFFFFFFF))
        self.assertEqual(changed.resource_ids[changed.strings.index("usesCleartextTraffic")], 0x010104EC)

    def test_android_resource_lookup_obtains_added_cleartext_attribute(self):
        # Android obtains styleable attributes by merging increasing resource IDs.
        # A later, smaller ID is skipped even though a name-based XML read finds it.
        for sdk_mode in (False, True):
            with self.subTest(sdk=sdk_mode):
                changed = self.source()
                changed.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", True, True,
                                    sdk_mode=sdk_mode)
                changed = Manifest(changed.encode())
                application = next(chunk for chunk in changed.chunks if chunk.kind == 0x102 and
                                   changed.strings[changed.start(chunk)[1]] == "application")
                found = None
                for attr in changed.start(application)[2]:
                    resource_id = changed.resource_ids[attr.name] if attr.name < len(changed.resource_ids) else 0
                    if resource_id > 0x010104EC:
                        break
                    if resource_id == 0x010104EC:
                        found = (attr.data_type, attr.data)
                        break
                self.assertEqual(found, (BOOLEAN, NONE))

    def test_attribute_resource_order_preserves_special_indices(self):
        manifest = self.source()
        application = next(chunk for chunk in manifest.chunks if chunk.kind == 0x102 and
                           manifest.strings[manifest.start(chunk)[1]] == "application")
        ns, tag, attrs, _ = manifest.start(application)
        attrs.reverse()
        special_names = [manifest.strings[attr.name] for attr in attrs[:3]]
        manifest._set_start(application, ns, tag, attrs, (1, 2, 3))
        _, _, rewritten, indices = manifest.start(application)
        resource_ids = [manifest.resource_ids[attr.name] for attr in rewritten]
        self.assertEqual(resource_ids, sorted(resource_ids))
        self.assertEqual([manifest.strings[rewritten[index - 1].name] for index in indices], special_names)

    def test_launcher_and_internal_unity_activity_are_distinct(self):
        nodes = elements(self.changed())
        activity_indices = [index for index, node in enumerate(nodes) if node["tag"] == "activity"]
        activities = {}
        for index in activity_indices:
            activity = nodes[index]
            children = []
            for node in nodes[index + 1:]:
                if len(node["parents"]) <= len(activity["parents"]):
                    break
                children.append(node)
            activities[attribute(activity, "name")] = (activity, children)
        launcher, launcher_children = activities["org.seraph.offline.SeraphActivity"]
        game, game_children = activities["org.seraph.offline.SeraphGameActivity"]
        self.assertEqual(attribute(game, "exported"), 0)
        self.assertEqual(sum(node["tag"] == "intent-filter" for node in launcher_children), 3)
        self.assertFalse(any(node["tag"] == "intent-filter" for node in game_children))
        self.assertTrue(any(node["tag"] == "meta-data" and attribute(node, "name") == "unityplayer.UnityActivity" for node in game_children))
        for key in ("theme", "configChanges", "screenOrientation", "launchMode"):
            self.assertEqual(attribute(launcher, key), attribute(game, key))

    def notification_chunk(self, manifest):
        return next(chunk for chunk in manifest.chunks if chunk.kind == 0x102 and
                    manifest.strings[manifest.start(chunk)[1]] == "meta-data" and
                    any(manifest.text(attr) == NOTIFICATION_ACTIVITY_METADATA
                        for attr in manifest.start(chunk)[2]))

    def test_notifications_enter_launcher_in_each_base_profile(self):
        self.assertIsNone(self.source().notification_open_activity())
        for network, sdk_mode in ((False, False), (True, False), (True, True)):
            with self.subTest(network=network, sdk=sdk_mode):
                manifest = self.source()
                manifest.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", network, True,
                                     sdk_mode=sdk_mode)
                manifest = Manifest(manifest.encode())
                self.assertEqual(manifest.notification_open_activity(), CLONE_LAUNCHER_ACTIVITY)
                metadata = [node for node in elements(manifest) if node["tag"] == "meta-data" and
                            attribute(node, "name") == NOTIFICATION_ACTIVITY_METADATA]
                self.assertEqual(len(metadata), 1)
                self.assertEqual(metadata[0]["parents"], ("manifest", "application"))
                self.assertEqual(metadata[0]["attributes"][(ANDROID_URI, "value")],
                                 (STRING, CLONE_LAUNCHER_ACTIVITY))
        for name in ("split_config.arm64_v8a.apk", "split_android_assetpack.apk"):
            self.assertIsNone(self.changed(name=name).notification_open_activity())

    def test_notification_target_cannot_bypass_launcher(self):
        for target in ("org.seraph.offline.SeraphGameActivity", "com.unity3d.player.UnityPlayerActivity"):
            with self.subTest(target=target):
                manifest = self.changed()
                manifest.set_attribute(self.notification_chunk(manifest), "value", target,
                                       resource_id=0x01010024)
                with self.assertRaisesRegex(ValueError, "launcher before Unity"):
                    Manifest(manifest.encode()).notification_open_activity()

    def test_notification_metadata_requires_one_application_leaf(self):
        manifest = self.changed()
        with self.assertRaisesRegex(ValueError, "existing notification"):
            manifest.add_notification_open_activity()
        index = manifest.chunks.index(self.notification_chunk(manifest))
        manifest.chunks[index:index] = [Chunk(node.kind, node.data) for node in manifest.chunks[index:index + 2]]
        with self.assertRaisesRegex(ValueError, "duplicated"):
            manifest.notification_open_activity()
        manifest = self.changed()
        index = manifest.chunks.index(self.notification_chunk(manifest))
        metadata = manifest.chunks[index:index + 2]
        del manifest.chunks[index:index + 2]
        activity_end = next(i for i, chunk in enumerate(manifest.chunks) if chunk.kind == 0x103 and
                            manifest.strings[struct.unpack_from("<I", chunk.data, 20)[0]] == "activity")
        manifest.chunks[activity_end:activity_end] = metadata
        with self.assertRaisesRegex(ValueError, "application child"):
            manifest.notification_open_activity()

    def test_notification_metadata_requires_string_and_android_namespace(self):
        for value, namespace in ((True, ANDROID_URI), (CLONE_LAUNCHER_ACTIVITY, "invalid-namespace")):
            with self.subTest(value=value, namespace=namespace):
                manifest = self.changed()
                manifest.set_attribute(self.notification_chunk(manifest), "value", value,
                                       namespace=namespace, resource_id=0x01010024)
                with self.assertRaises(ValueError):
                    Manifest(manifest.encode()).notification_open_activity()

    def test_provider_classes_are_preserved_and_authorities_separated(self):
        original, changed = elements(self.source()), elements(self.changed())
        old_providers = [node for node in original if node["tag"] == "provider"]
        new_providers = [node for node in changed if node["tag"] == "provider"]
        self.assertEqual(len(old_providers), 4)
        self.assertEqual([attribute(node, "name") for node in old_providers], [attribute(node, "name") for node in new_providers])
        self.assertTrue(all(attribute(node, "authorities").startswith("com.heavenburnsred.seraph.") for node in new_providers))
        self.assertTrue(any(node["tag"] == "package" and attribute(node, "name") == "com.heavenburnsred" for node in changed))

    def test_utf8_and_utf16_pools_preserve_non_ascii_label(self):
        original = self.source()
        original.flags |= 0x100
        encoded = Manifest(original.encode())
        self.assertEqual(elements(original), elements(encoded))
        encoded.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", False, True)
        self.assertEqual(attribute(next(node for node in elements(Manifest(encoded.encode())) if node["tag"] == "application"), "label"), "Seraph 离线测试")

    def test_invalid_envelope_is_rejected(self):
        with self.assertRaises(ValueError):
            Manifest(b"not binary XML")
        data = bytearray(self.source().encode())
        struct.pack_into("<I", data, 4, len(data) - 4)
        with self.assertRaises(ValueError):
            Manifest(bytes(data))

    def test_sdk_mode_adds_only_exact_application_boolean(self):
        legacy = self.changed(network=True)
        sdk = self.source()
        sdk.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", True, True, sdk_mode=True)
        sdk = Manifest(sdk.encode())
        self.assertIs(sdk.sdk_direct_mode_metadata(), True)
        nodes = elements(sdk)
        metadata = [node for node in nodes if node["tag"] == "meta-data" and attribute(node, "name") == "skip_decryption"]
        self.assertEqual(len(metadata), 1)
        self.assertEqual(metadata[0]["parents"], ("manifest", "application"))
        self.assertEqual(metadata[0]["attributes"][(ANDROID_URI, "value")], (BOOLEAN, NONE))
        self.assertEqual(sdk.resource_ids[sdk.strings.index("value")], 0x01010024)
        self.assertEqual(elements(legacy), [node for node in nodes if node not in metadata])

    def test_off_and_legacy_network_modes_preserve_sdk_absence(self):
        for name in ("base.apk", "split_config.arm64_v8a.apk", "split_android_assetpack.apk"):
            for network in (False, True):
                with self.subTest(apk=name, network=network):
                    self.assertIsNone(self.changed(network=network, name=name).sdk_direct_mode_metadata())

    def sdk_manifest(self):
        manifest = self.source()
        manifest.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", True, True, sdk_mode=True)
        return manifest

    def sdk_chunk(self, manifest):
        return next(chunk for chunk in manifest.chunks if chunk.kind == 0x102 and
                    manifest.strings[manifest.start(chunk)[1]] == "meta-data" and
                    any(manifest.text(attr) == "skip_decryption" for attr in manifest.start(chunk)[2]))

    def test_sdk_metadata_cannot_overwrite_existing_node(self):
        with self.assertRaises(ValueError):
            self.sdk_manifest().add_sdk_direct_mode_metadata()

    def test_sdk_metadata_string_true_is_rejected(self):
        manifest = self.sdk_manifest()
        manifest.set_attribute(self.sdk_chunk(manifest), "value", "true", resource_id=0x01010024)
        with self.assertRaises(ValueError):
            Manifest(manifest.encode()).sdk_direct_mode_metadata()

    def test_sdk_metadata_raw_string_boolean_is_rejected(self):
        manifest = self.sdk_manifest()
        chunk = self.sdk_chunk(manifest)
        ns, tag, attrs, indices = manifest.start(chunk)
        value = next(attr for attr in attrs if manifest.strings[attr.name] == "value")
        value.raw_value = manifest.intern("true")
        manifest._set_start(chunk, ns, tag, attrs, indices)
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_duplicate_sdk_metadata_is_rejected(self):
        manifest = self.sdk_manifest()
        index = manifest.chunks.index(self.sdk_chunk(manifest))
        manifest.chunks[index:index] = [Chunk(node.kind, node.data) for node in manifest.chunks[index:index + 2]]
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_sdk_metadata_in_activity_is_rejected(self):
        manifest = self.sdk_manifest()
        index = manifest.chunks.index(self.sdk_chunk(manifest))
        metadata = manifest.chunks[index:index + 2]
        del manifest.chunks[index:index + 2]
        activity_end = next(index for index, chunk in enumerate(manifest.chunks) if chunk.kind == 0x103 and
                            manifest.strings[struct.unpack_from("<I", chunk.data, 20)[0]] == "activity")
        manifest.chunks[activity_end:activity_end] = metadata
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_sdk_metadata_android_value_resource_id_is_required(self):
        manifest = self.sdk_manifest()
        manifest.resource_ids[manifest.strings.index("value")] = 0x01010001
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_sdk_metadata_resource_attribute_cannot_override_boolean(self):
        manifest = self.sdk_manifest()
        manifest.set_attribute(self.sdk_chunk(manifest), "resource", "public disposable resource text")
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_sdk_metadata_must_be_a_leaf(self):
        manifest = self.sdk_manifest()
        index = manifest.chunks.index(self.sdk_chunk(manifest))
        tag = manifest.intern("unexpected-sdk-child")
        start = Chunk(0x102, struct.pack("<HHIII", 0x102, 16, 36, 0, NONE) +
                      struct.pack("<IIHHHHHH", NONE, tag, 20, 20, 0, 0, 0, 0))
        end = Chunk(0x103, struct.pack("<HHIII", 0x103, 16, 24, 0, NONE) + struct.pack("<II", NONE, tag))
        manifest.chunks[index + 1:index + 1] = [start, end]
        with self.assertRaises(ValueError):
            manifest.sdk_direct_mode_metadata()

    def test_sdk_mode_rejects_network_off_original_package_and_split(self):
        for package, network, base in (("com.heavenburnsred.seraph", False, True),
                                       ("com.heavenburnsred", True, True),
                                       ("com.heavenburnsred.seraph", True, False)):
            with self.subTest(package=package, network=network, base=base), self.assertRaises(ValueError):
                self.source().coexistence(package, "Seraph 离线测试", network, base, sdk_mode=True)

    def test_sdk_metadata_survives_utf8_and_utf16_roundtrip(self):
        for flags in (0, 0x100):
            manifest = self.source()
            manifest.flags = (manifest.flags & ~0x100) | flags
            manifest.coexistence("com.heavenburnsred.seraph", "Seraph 离线测试", True, True, sdk_mode=True)
            self.assertEqual(elements(manifest), elements(Manifest(manifest.encode())))
            self.assertIs(Manifest(manifest.encode()).sdk_direct_mode_metadata(), True)


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--inputs", type=Path, required=True)
    args, remaining = parser.parse_known_args()
    ManifestTests.input_root = args.inputs
    unittest.main(argv=[__file__, *remaining])
