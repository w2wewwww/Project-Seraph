import gzip
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tarfile
import tempfile
import unittest
from unittest import mock

SCRIPTS = Path(__file__).resolve().parents[1] / "scripts"
sys.path.insert(0, str(SCRIPTS))
import prepare_termux_offline as offline

INSTALLER = SCRIPTS.parent / "termux" / "install-offline.sh"
AWK = os.environ.get("SERAPH_TEST_AWK") or shutil.which("awk")


def installer_checksum_program():
    # Execute the actual installer parser without invoking installation or its
    # mandatory Termux-session check. Corpus expectations do not share parsing
    # code with the installer.
    text = INSTALLER.read_text(encoding="utf-8")
    begin = "if ! expected=$(awk '\n"
    end = "' \"$materials/offline-repo.sha256\"); then"
    return text.split(begin, 1)[1].split(end, 1)[0]


class ChecksumRecordBoundaryTests(unittest.TestCase):
    @unittest.skipUnless(AWK, "an awk runtime is required; run this corpus in Termux")
    def test_lf_crlf_and_missing_final_newline_use_same_digest(self):
        digest = "abcdef0123456789" * 4
        for raw in ((digest + "  offline-repo.tar.gz\n").encode(),
                    (digest + "  offline-repo.tar.gz\r\n").encode(),
                    (digest + "\toffline-repo.tar.gz").encode()):
            with self.subTest(raw=raw):
                result = subprocess.run([AWK, installer_checksum_program()], input=raw, capture_output=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.rstrip(b"\r\n"), digest.encode())

    @unittest.skipUnless(AWK, "an awk runtime is required; run this corpus in Termux")
    def test_malformed_hash_paths_and_multiple_records_fail_without_digest(self):
        digest = "abcdef0123456789" * 4
        record = digest + "  offline-repo.tar.gz"
        cases = ["", record + "\n\n", record + "\n" + record + "\n", record + "\r\r\n",
                 digest[:-1] + "  offline-repo.tar.gz\n", digest + "0  offline-repo.tar.gz\n",
                 digest.upper() + "  offline-repo.tar.gz\n", "g" + digest[1:] + "  offline-repo.tar.gz\n",
                 "\ufeff" + record + "\n", digest + "  ../offline-repo.tar.gz\n",
                 digest + "  /offline-repo.tar.gz\n", digest + "  *offline-repo.tar.gz\n",
                 digest + "  offline-repo.tar.gz extra\n", digest + "  offline-repo.tar.gz\rX\n",
                 digest + "\r  offline-repo.tar.gz\n", digest + "  offline-repo.tar.gz\x00\n"]
        for record in cases:
            with self.subTest(record=record):
                result = subprocess.run([AWK, installer_checksum_program()], input=record.encode(), capture_output=True)
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(result.stdout, b"")


def signed_fixture(raw):
    compressed = gzip.compress(raw, mtime=0)
    lines = ["-----BEGIN PGP SIGNED MESSAGE-----", "Hash: SHA256", "", "Suite: stable", "SHA256:"]
    for name, value in (("Packages", raw), ("Packages.gz", compressed)):
        lines.append(f" {hashlib.sha256(value).hexdigest()} {len(value)} main/binary-aarch64/{name}")
    lines.extend(["-----BEGIN PGP SIGNATURE-----", "synthetic test only", "-----END PGP SIGNATURE-----", ""])
    return "\n".join(lines).encode(), compressed


class OfflineRepositoryBoundaryTests(unittest.TestCase):
    def test_dependencies_include_cycles_alternatives_predepends_and_providers(self):
        raw = b"""Package: application
Architecture: aarch64
Depends: missing | virtual-transport, b
Pre-Depends: a

Package: a
Architecture: all
Depends: b

Package: b
Architecture: aarch64
Depends: a

Package: transport
Architecture: aarch64
Provides: virtual-transport (= 2)

Package: foreign
Architecture: x86_64

"""
        packages = offline.parse_packages(raw)
        selected = offline.dependency_closure(packages, ("application",))
        self.assertEqual({p["Package"] for p in selected}, {"application", "a", "b", "transport"})
        self.assertNotIn("foreign", packages)

    def test_missing_dependency_fails_closed(self):
        with self.assertRaisesRegex(ValueError, "unresolved dependency"):
            offline.dependency_closure({"root": {"Package": "root", "Depends": "absent"}}, ("root",))

    def test_repository_paths_refuse_traversal_and_special_names(self):
        for value in ("../secret.deb", "/pool/a/a.deb", "pool/../a.deb", "pool\\a.deb", "pool/a.deb?query", "pool//a.deb", "pool/./a.deb", "pool/a\x00.deb"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                offline.safe_pool_path(value)
        self.assertEqual(offline.safe_pool_path("pool/o/openssl_1:3.6.5_aarch64.deb"), "pool/o/openssl_1:3.6.5_aarch64.deb")

    def test_index_must_match_both_release_checksums(self):
        release, compressed = signed_fixture(b"Package: root\n\n")
        self.assertEqual(offline.verified_index(release, compressed)[0], b"Package: root\n\n")
        for damaged_release, damaged_index in ((release, compressed + b"extra"), (release.replace(b"SHA256:", b"SHA512:"), compressed), (release.replace(hashlib.sha256(b"Package: root\n\n").hexdigest().encode(), b"0" * 64), compressed)):
            with self.assertRaises(ValueError):
                offline.verified_index(damaged_release, damaged_index)

    def test_epoch_is_retained_in_archive_but_never_in_windows_cache_filename(self):
        content = b"synthetic-deb"
        digest = hashlib.sha256(content).hexdigest()
        pool = "pool/o/openssl_1:3.6.5_aarch64.deb"
        raw = f"Package: root\nArchitecture: aarch64\nVersion: 1:3.6.5\nFilename: {pool}\nSHA256: {digest}\nSize: {len(content)}\n\n".encode()
        release, compressed = signed_fixture(raw)
        with tempfile.TemporaryDirectory() as parent:
            metadata = Path(parent) / "metadata"
            output = Path(parent) / "offline-apt"
            metadata.mkdir()
            (metadata / "InRelease").write_bytes(release)
            (metadata / "Packages.gz").write_bytes(compressed)
            def synthetic_fetch(url, destination, *args):
                self.assertIn("1%3A3.6.5", url)
                self.assertNotIn(":", destination.name)
                destination.parent.mkdir(parents=True, exist_ok=True)
                destination.write_bytes(content)
                return destination
            with mock.patch.object(offline, "ROOT_PACKAGES", ("root",)), mock.patch.object(offline, "dependency_closure", side_effect=lambda packages: [packages["root"]]), mock.patch.object(offline, "fetch", side_effect=synthetic_fetch):
                offline.prepare(output, metadata)
            with tarfile.open(output / "offline-repo.tar.gz", "r:gz") as archive:
                self.assertEqual(archive.extractfile(pool).read(), content)
            manifest = json.loads((output / "offline-manifest.json").read_text())
            checksum = (output / "offline-repo.sha256").read_bytes()
            self.assertEqual(checksum, (offline.file_sha256(output / "offline-repo.tar.gz") + "  offline-repo.tar.gz\n").encode("ascii"))
            self.assertNotIn(b"\r", checksum)
            self.assertFalse(manifest["releaseSignatureVerifiedOnHost"])
            self.assertTrue(manifest["aptSignatureVerificationRequired"])
            self.assertEqual(manifest["packages"][0]["cacheFile"], f"package-cache/{digest}.deb")

    def test_snapshot_retains_signed_release_with_unbundled_compression_formats(self):
        content = b"synthetic-deb"
        digest = hashlib.sha256(content).hexdigest()
        pool = "pool/r/root_1_aarch64.deb"
        raw = f"Package: root\nArchitecture: aarch64\nVersion: 1\nFilename: {pool}\nSHA256: {digest}\nSize: {len(content)}\n\n".encode()
        release, compressed = signed_fixture(raw)
        # Official metadata can advertise additional formats that a deliberately
        # minimal offline snapshot does not carry. Preserve those signed bytes.
        extra = (" " + "f" * 64 + " 42 main/binary-aarch64/Packages.bz2\n"
                 + " " + "e" * 64 + " 43 main/binary-aarch64/Packages.xz\n").encode()
        release = release.replace(b"-----BEGIN PGP SIGNATURE-----", extra + b"-----BEGIN PGP SIGNATURE-----")
        with tempfile.TemporaryDirectory() as parent:
            metadata = Path(parent) / "metadata"
            output = Path(parent) / "offline-apt"
            metadata.mkdir()
            (metadata / "InRelease").write_bytes(release)
            (metadata / "Packages.gz").write_bytes(compressed)
            def synthetic_fetch(url, destination, *args):
                destination.parent.mkdir(parents=True, exist_ok=True)
                destination.write_bytes(content)
                return destination
            with mock.patch.object(offline, "ROOT_PACKAGES", ("root",)), mock.patch.object(offline, "dependency_closure", side_effect=lambda packages: [packages["root"]]), mock.patch.object(offline, "fetch", side_effect=synthetic_fetch):
                offline.prepare(output, metadata)
            with tarfile.open(output / "offline-repo.tar.gz", "r:gz") as archive:
                self.assertEqual(archive.extractfile("dists/stable/InRelease").read(), release)
                self.assertEqual(archive.extractfile("dists/stable/main/binary-aarch64/Packages").read(), raw)
                self.assertEqual(archive.extractfile("dists/stable/main/binary-aarch64/Packages.gz").read(), compressed)
                self.assertNotIn("dists/stable/main/binary-aarch64/Packages.bz2", archive.getnames())
                self.assertNotIn("dists/stable/main/binary-aarch64/Packages.xz", archive.getnames())
            self.assertEqual(offline.verified_index(release, compressed)[0], raw)

    def test_complete_bad_partial_is_replaced_without_range_loop(self):
        content = b"correct-package"
        digest = hashlib.sha256(content).hexdigest()
        response = mock.MagicMock()
        response.status = 200
        response.read.side_effect = [content, b""]
        response.__enter__.return_value = response
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(offline.urllib.request, "urlopen", return_value=response) as urlopen:
            destination = Path(parent) / "file.deb"
            destination.with_name("file.deb.part").write_bytes(b"x" * len(content))
            offline.fetch("https://example.invalid/package.deb", destination, digest, len(content))
            self.assertEqual(destination.read_bytes(), content)
            self.assertIsNone(urlopen.call_args.args[0].get_header("Range"))

    def test_resume_requires_correct_content_range(self):
        content = b"abcdefgh"
        digest = hashlib.sha256(content).hexdigest()
        bad = mock.MagicMock()
        bad.status = 206
        bad.headers = {"Content-Range": "bytes 1-7/8"}
        bad.__enter__.return_value = bad
        good = mock.MagicMock()
        good.status = 200
        good.read.side_effect = [content, b""]
        good.__enter__.return_value = good
        with tempfile.TemporaryDirectory() as parent, mock.patch.object(offline.urllib.request, "urlopen", side_effect=[bad, good]), mock.patch.object(offline.time, "sleep"):
            destination = Path(parent) / "file.deb"
            destination.with_name("file.deb.part").write_bytes(b"abc")
            offline.fetch("https://example.invalid/package.deb", destination, digest, len(content))
            self.assertEqual(destination.read_bytes(), content)

    def test_unrelated_output_directory_is_preserved(self):
        with tempfile.TemporaryDirectory() as parent:
            output = Path(parent) / "unrelated"
            output.mkdir()
            sentinel = output / "existing.txt"
            sentinel.write_text("preserve")
            with self.assertRaisesRegex(ValueError, "does not belong"):
                offline.prepare(output)
            self.assertEqual(sentinel.read_text(), "preserve")


if __name__ == "__main__":
    unittest.main()
