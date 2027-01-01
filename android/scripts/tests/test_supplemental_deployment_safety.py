"""Bounded destination and checksum tests; no device or game data is accessed."""
import importlib.util
from pathlib import Path
import tempfile
from types import SimpleNamespace
import unittest
from unittest.mock import patch

MODULE_PATH = Path(__file__).resolve().parents[1] / 'deploy-supplemental-bundles.py'
SPEC = importlib.util.spec_from_file_location('supplemental_deployment', MODULE_PATH)
deploy = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(deploy)


class DeploymentTests(unittest.TestCase):
    def rejected(self, callback, code):
        with self.assertRaisesRegex(ValueError, '^' + code + '$'):
            callback()

    def test_only_clone_root_can_receive_stage(self):
        expected = deploy.CLONE_ROOT + '/SeraphResources/Android/.staging-2027.assets+2-' + 'a'*32
        self.assertEqual(deploy.bounded_stage(deploy.CLONE_ROOT, 'a'*32, '2027.assets+2'), expected)
        for root in (deploy.CLONE_ROOT.replace('.seraph', ''), deploy.CLONE_ROOT + '/cache',
                     deploy.CLONE_ROOT + '\n', '/storage/../' + deploy.CLONE_ROOT.lstrip('/'),
                     deploy.CLONE_ROOT.lstrip('/')):
            self.rejected(lambda: deploy.bounded_stage(root, 'a'*32, '2027.assets+2'),
                          'supplemental-deploy-clone-root-invalid')

    def test_stage_identity_rejects_path_and_shell_tokens(self):
        for value in ('../a', 'a'*31, 'A'*32, 'a'*32 + ';id', 'a'*32 + '\n'):
            self.rejected(lambda: deploy.bounded_stage(deploy.CLONE_ROOT, value, '2027.assets+2'),
                          'supplemental-deploy-stage-id-invalid')

    def test_resource_label_cannot_change_the_destination_boundary(self):
        for version in ('../files', 'a/b', 'x;id', 'x\n', 'a'*65):
            self.rejected(lambda: deploy.bounded_stage(deploy.CLONE_ROOT, 'a'*32, version),
                          'resource-version-invalid')

    def test_checksum_names_are_only_version_bundles(self):
        row = dict(version='a'*32, observedSha256='b'*64)
        self.assertEqual(deploy.checksum_manifest([row]), ('b'*64 + '  ' + 'a'*32 + '.bundle\n').encode())
        for key, value in [('version', '../account.db'), ('version', 'a'*32 + '\n'),
                           ('observedSha256', 'b'*63), ('observedSha256', 'B'*64)]:
            self.rejected(lambda: deploy.checksum_manifest([dict(row, **{key: value})]),
                          'supplemental-deploy-file-identity-invalid')

    def test_conflicting_version_is_rejected(self):
        row = dict(version='a'*32, observedSha256='b'*64)
        self.rejected(lambda: deploy.checksum_manifest([row, dict(row, observedSha256='c'*64)]),
                      'supplemental-deploy-duplicate-version')

    def test_device_identifier_rejects_command_injection(self):
        with tempfile.TemporaryDirectory() as directory:
            adb = Path(directory) / 'adb.exe'; adb.write_bytes(b'disposable')
            for serial in ('', 'serial;id', 'serial\n', 'serial other-device'):
                self.rejected(lambda: deploy.Device(adb, serial), 'supplemental-deploy-device-invalid')

    def test_other_package_identity_cannot_start_root_work(self):
        with tempfile.TemporaryDirectory() as directory:
            adb = Path(directory) / 'adb.exe'; adb.write_bytes(b'disposable')
            device = deploy.Device(adb, 'fixture')
            with patch.object(device, 'run', return_value='package:com.heavenburnsred uid:10494\n'), \
                 patch.object(device, 'root') as root:
                self.rejected(device.identity, 'supplemental-deploy-clone-uid-invalid')
                root.assert_not_called()

    def test_reports_clone_state_without_stopping_app(self):
        with tempfile.TemporaryDirectory() as directory:
            adb = Path(directory) / 'adb.exe'; adb.write_bytes(b'disposable')
            device = deploy.Device(adb, 'fixture')
            replies = [SimpleNamespace(returncode=0, stdout=b'123\n'),
                       SimpleNamespace(returncode=1, stdout=b'')]
            with patch.object(deploy.subprocess, 'run', side_effect=replies) as run:
                self.assertTrue(device.is_running())
                self.assertFalse(device.is_running())
                self.assertEqual(run.call_count, 2)
                for call in run.call_args_list:
                    self.assertEqual(call.args[0][-3:], ['shell', 'pidof', deploy.PACKAGE])

    def test_unknown_process_state_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            adb = Path(directory) / 'adb.exe'; adb.write_bytes(b'disposable')
            device = deploy.Device(adb, 'fixture')
            with patch.object(deploy.subprocess, 'run', return_value=SimpleNamespace(returncode=2, stdout=b'')):
                self.rejected(device.is_running, 'supplemental-deploy-clone-state-unknown')


if __name__ == '__main__':
    unittest.main()
