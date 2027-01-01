#!/usr/bin/env python3
"""Prepare an independent response-signing identity without changing a running service."""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys

from cryptography.exceptions import InvalidSignature
from cryptography.hazmat.primitives import hashes, serialization
from cryptography.hazmat.primitives.asymmetric import padding, rsa

KIT_ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(KIT_ROOT / "scripts"))
from prepare_instance import read_instance, safe_environment


def sha256(path: Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()


def export_public_formats(public: rsa.RSAPublicKey, directory: Path) -> dict:
    directory.mkdir(parents=True, exist_ok=True)
    pkcs1 = public.public_bytes(serialization.Encoding.DER, serialization.PublicFormat.PKCS1)
    encoded = base64.b64encode(pkcs1).decode("ascii") + "\n"
    (directory / "server-signing-pkcs1.der").write_bytes(pkcs1)
    (directory / "server-signing-pkcs1.base64.txt").write_text(encoded, encoding="ascii", newline="\n")
    # Verify both import forms preserve the exact public RSA numbers.
    imported = serialization.load_der_public_key(pkcs1)
    if not isinstance(imported, rsa.RSAPublicKey) or imported.public_numbers() != public.public_numbers():
        raise ValueError("PKCS#1 public export changed RSA parameters")
    return {name: {"bytes": (directory / name).stat().st_size, "sha256": sha256(directory / name)} for name in ("server-signing-public.pem", "server-signing-spki.der", "server-signing-pkcs1.der", "server-signing-pkcs1.base64.txt")}


def prepare(args) -> dict:
    instance = args.instance.resolve(strict=True)
    marker = read_instance(instance)
    output = args.output.resolve()
    if output == KIT_ROOT or KIT_ROOT in output.parents or output == instance or output.is_relative_to(instance):
        raise ValueError("public test materials must use a separate external build directory")
    identity = {"schemaVersion": 1, "kind": "seraph-android-signature-test", "instanceId": marker["instanceId"]}
    identity_path = output / "identity.json"
    if output.exists() and any(output.iterdir()):
        if not identity_path.is_file() or json.loads(identity_path.read_text()) != identity:
            raise ValueError("output identity does not match this isolated test instance")
    private = instance / "private"
    if private.is_symlink() or not private.is_dir():
        raise ValueError("use this instance's ordinary private directory")
    key_name = args.key_filename
    if not isinstance(key_name, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9._-]{0,95}", key_name) or key_name in {".", ".."}:
        raise ValueError("test key filename must be one bounded private-directory basename")
    output.mkdir(parents=True, exist_ok=True)
    identity_path.write_text(json.dumps(identity, indent=2) + "\n")
    key_path = private / key_name
    if key_path.is_symlink():
        raise ValueError("test key cannot be a symbolic link")
    if not key_path.exists():
        key = rsa.generate_private_key(public_exponent=65537, key_size=2048)
        content = key.private_bytes(serialization.Encoding.PEM, serialization.PrivateFormat.TraditionalOpenSSL, serialization.NoEncryption())
        descriptor = os.open(key_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(descriptor, "wb") as stream:
            stream.write(content)
    key_path.chmod(0o600)
    key_bytes = key_path.read_bytes()
    key = serialization.load_pem_private_key(key_bytes, password=None)
    if not isinstance(key, rsa.RSAPrivateKey) or key.key_size != 2048:
        raise ValueError("the independent signing test requires RSA-2048")
    running_configuration = instance / "lilypad" / "config.android-test.yaml"
    if running_configuration.is_symlink():
        raise ValueError("test configuration cannot be a symbolic link")
    original = running_configuration.read_text(encoding="utf-8-sig")
    original_sha = sha256(running_configuration)
    # Lilypad's runtime treats private_key_pem as a file path and opens it in
    # cmd/lilypad.buildSigner. Keep the key in its 0600 private file; embedding
    # the PEM here makes the service try to open the key text as a filename and
    # can echo the entire private key in its startup error.
    replacement = f'signing:\n  mode: "rsa"\n  private_key_pem: "../private/{key_name}"\n'
    preview, count = re.subn(r'(?m)^signing:\n  mode: "noop"\n', lambda _: replacement, original, count=1)
    if count != 1:
        raise ValueError("preview requires this generated test configuration's explicit noop signing block")
    preview_path = private / "config.android-signed-preview.yaml"
    if preview_path.is_symlink():
        raise ValueError("preview configuration cannot be a symbolic link")
    preview_path.write_text(preview, encoding="utf-8", newline="\n")
    preview_path.chmod(0o600)
    work = output / "work"
    work.mkdir(exist_ok=True)
    source = args.lilypad_source.resolve(strict=True)
    fingerprints = {}
    for name in ("go.mod", "go.sum", "LICENSE"):
        shutil.copyfile(source / name, work / name)
    for directory in ("config", "protocol", "codec", "sign"):
        destination = work / "internal" / directory
        destination.mkdir(parents=True, exist_ok=True)
        for source_file in sorted((source / "internal" / directory).glob("*.go")):
            if source_file.name.endswith("_test.go") or source_file.is_symlink():
                continue
            shutil.copyfile(source_file, destination / source_file.name)
            fingerprints[f"internal/{directory}/{source_file.name}"] = sha256(source_file)
    helper = work / "cmd" / "signaturecheck" / "main.go"
    helper.parent.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(KIT_ROOT / "tools" / "signaturecheck.go.in", helper)
    environment = safe_environment()
    environment.update({"GOCACHE": str(args.go_cache.resolve()), "GOMODCACHE": str(args.go_mod_cache.resolve()), "GOTOOLCHAIN": "local", "GOENV": "off", "GOWORK": "off", "GOOS": "windows", "GOARCH": "amd64", "CGO_ENABLED": "0", "GOMAXPROCS": "4", "GOFLAGS": ""})
    temp = work / "tmp"
    temp.mkdir(exist_ok=True)
    environment.update({"TEMP": str(temp), "TMP": str(temp)})
    go = str(args.go.resolve(strict=True))
    version = subprocess.run([go, "version"], env=environment, stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True, check=True).stdout.strip()
    if "go1.26.6 " not in version:
        raise ValueError("the validation helper requires the recorded Go 1.26.6 toolchain")
    helper_executable = work / "signaturecheck.exe"
    with (work / "build.log").open("w") as log:
        subprocess.run([go, "build", "-mod=readonly", "-p", "2", "-trimpath", "-buildvcs=false", "-ldflags=-s -w", "-o", str(helper_executable), "./cmd/signaturecheck"], cwd=work, env=environment, stdout=log, stderr=subprocess.STDOUT, check=True)
    with (work / "verification.log").open("w") as log:
        subprocess.run([str(helper_executable), "-key", str(key_path), "-config", str(preview_path), "-output", str(output)], cwd=instance / "lilypad", env=environment, stdout=log, stderr=subprocess.STDOUT, check=True)
    public = key.public_key()
    public_der = public.public_bytes(serialization.Encoding.DER, serialization.PublicFormat.SubjectPublicKeyInfo)
    if public_der != (output / "public" / "server-signing-spki.der").read_bytes():
        raise ValueError("Go and Python public-key exports differ")
    public_formats = export_public_formats(public, output / "public")
    numbers = public.public_numbers()
    parameters = {"schemaVersion": 1, "keyBits": key.key_size, "Modulus": base64.b64encode(numbers.n.to_bytes(256, "big")).decode(), "Exponent": base64.b64encode(numbers.e.to_bytes((numbers.e.bit_length() + 7) // 8, "big")).decode(), "spkiSha256": hashlib.sha256(public_der).hexdigest(), "pkcs1Sha256": public_formats["server-signing-pkcs1.der"]["sha256"], "signatureAlgorithm": "RSA/PKCS#1 v1.5/SHA-1"}
    (output / "public" / "server-rsa-parameters.json").write_text(json.dumps(parameters, indent=2) + "\n")
    go_result = json.loads((output / "go-verification.json").read_text())
    independent = []
    for sample in go_result["samples"]:
        directory = output / "samples" / sample["name"]
        wire = (directory / "wire.bin").read_bytes()
        signature = base64.b64decode((directory / "x-signature.txt").read_text().strip(), validate=True)
        sample_public = serialization.load_pem_public_key((directory / "public.pem").read_bytes())
        try:
            sample_public.verify(signature, wire, padding.PKCS1v15(), hashes.SHA1())
            accepted = True
        except InvalidSignature:
            accepted = False
        if accepted != sample["expectedAccepted"] or hashlib.sha256(wire).hexdigest() != sample["wireSha256"]:
            raise ValueError("independent Python verification did not match the actual server sample")
        independent.append({"name": sample["name"], "expectedAccepted": sample["expectedAccepted"], "observedAccepted": accepted})
    if sha256(running_configuration) != original_sha:
        raise ValueError("the running configuration changed during preparation")
    manifest = {**identity, "privateKeyFileName": key_name, "publicKeySpkiSha256": parameters["spkiSha256"], "publicKeyFormats": public_formats, "publicParameters": "public/server-rsa-parameters.json", "previewConfiguration": str(preview_path), "previewConfigurationIsPrivate": True, "privateKeyIncludedInPublicMaterials": False, "sourceFingerprints": fingerprints, "goVersion": version, "goVerification": go_result, "independentPythonVerification": independent, "runningConfigurationUnchanged": True, "servicesRestarted": False, "actualAndroidPublicKeyImportTested": False, "actualAndroidReplyVerificationTested": False}
    (output / "manifest.json").write_text(json.dumps(manifest, indent=2) + "\n")
    return {"ok": True, "output": str(output), "publicKeySpkiSha256": parameters["spkiSha256"], "previewConfiguration": str(preview_path), "samples": independent, "activeConfigurationChanged": False, "actualAndroidVerificationTested": False}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--instance", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--lilypad-source", required=True, type=Path)
    parser.add_argument("--go", required=True, type=Path)
    parser.add_argument("--go-cache", required=True, type=Path)
    parser.add_argument("--go-mod-cache", required=True, type=Path)
    parser.add_argument("--key-filename", default="android-response-signing-test.pem")
    args = parser.parse_args()
    try:
        print(json.dumps(prepare(args), indent=2))
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        parser.exit(1, f"signature material preparation failed: {error}\n")
