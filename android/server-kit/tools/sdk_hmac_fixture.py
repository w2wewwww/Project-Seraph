#!/usr/bin/env python3
"""Synthetic Android SDK OAuth/HMAC context fixtures; never a live SDK shim."""
from __future__ import annotations

import argparse
import base64
import hashlib
import hmac
import json
from pathlib import Path
import re
from urllib.parse import quote, unquote, urlsplit

SYNTHETIC_SECRET = "seraph-synthetic-only-do-not-deploy"


def percent(value: str | None) -> str:
    # The inspected helper iterates Java UTF-16 chars. All protocol fixture
    # inputs are BMP, so Python's UTF-8 encoding has the same result. Do not
    # claim the client's isolated-surrogate/non-BMP behavior from these tests.
    if value is None:
        return "null"
    if any(ord(c) >= 0x10000 or 0xD800 <= ord(c) <= 0xDFFF for c in value):
        raise ValueError("fixture evaluator accepts BMP characters only")
    return quote(value, safe="-._~", encoding="utf-8", errors="strict")


def canonical_uri(url: str) -> str:
    parts = urlsplit(url)
    scheme = url.split(":", 1)[0]  # Java URI retains scheme case.
    if not parts.netloc or scheme not in ("http", "https") or parts.fragment:
        raise ValueError("a complete HTTP(S) fixture URL without a fragment is required")
    if "@" in parts.netloc or "%" in parts.netloc:
        raise ValueError("userinfo and escaped authorities are outside the fixture scope")
    authority = parts.netloc
    if (scheme, parts.port) in (("http", 80), ("https", 443)):
        authority = authority[:authority.rfind(":")]
    return scheme + "://" + authority + (parts.path or "/")


def base_string(method: str, url: str, parameters: dict[str, str | None]) -> str:
    values = dict(parameters)
    query = url.split("?", 1)[1] if "?" in url else ""
    if query:
        # This is an observed SDK detail: query strings are copied raw into a
        # TreeMap, without URL decoding, and the last duplicate wins.
        for field in query.split("&"):
            name, separator, value = field.partition("=")
            values[name] = value if separator else None
    values.pop("oauth_signature", None)
    if not values:
        raise ValueError("a non-signature OAuth parameter is required")
    normalized = "&".join(percent(name) + "=" + percent(values[name]) for name in sorted(values))
    return percent(method) + "&" + percent(canonical_uri(url)) + "&" + percent(normalized)


def signature(method: str, url: str, parameters: dict[str, str | None], secret: str) -> str:
    digest = hmac.new(secret.encode("utf-8"), base_string(method, url, parameters).encode("utf-8"), hashlib.sha1).digest()
    return base64.b64encode(digest).decode("ascii")


def make_header(method: str, url: str, parameters: dict[str, str], secret: str) -> str:
    values = dict(parameters)
    values["oauth_signature"] = signature(method, url, values, secret)
    return "OAuth " + ", ".join(name + '="' + percent(value) + '"' for name, value in sorted(values.items()))


def parse_header(header: str) -> dict[str, str]:
    if not header.startswith("OAuth ") or not header[6:]:
        raise ValueError("an OAuth response header is required")
    values = {}
    for field in header[6:].split(", "):
        match = re.fullmatch(r'([A-Za-z_][A-Za-z0-9_.-]*)="([^"\r\n]*)"', field)
        if not match or match[1] in values:
            raise ValueError("malformed or duplicate OAuth parameter")
        values[match[1]] = unquote(match[2], encoding="utf-8", errors="strict")
    if "oauth_signature" not in values:
        raise ValueError("the OAuth signature is required")
    return values


def verify_context(method: str, url: str, header: str, secret: str) -> bool:
    try:
        values = parse_header(header)
        expected = signature(method, url, values, secret)
        return hmac.compare_digest(values["oauth_signature"], expected)
    except (ValueError, UnicodeError):
        return False


def generate(output: Path) -> dict:
    output = output.resolve()
    source = Path(__file__).resolve().parents[1]
    if output == source or source in output.parents:
        raise ValueError("synthetic fixture outputs must stay outside source")
    if output.exists() and any(output.iterdir()):
        raise ValueError("preserve an existing fixture directory")
    output.mkdir(parents=True, exist_ok=True)
    method = "GET"
    url = "http://127.0.0.1:18767/v1.0/client/app/config?platform=android"
    body = '{"result":"OK","config":{}}\n'
    parameters = {"oauth_nonce": "synthetic-nonce", "oauth_timestamp": "1806441600", "oauth_signature_method": "HMAC-SHA1",
                  "oauth_body_hash": base64.b64encode(hashlib.sha1(body.encode()).digest()).decode()}
    header = make_header(method, url, parameters, SYNTHETIC_SECRET)
    samples = [
        {"name": "valid-context", "method": method, "url": url, "header": header, "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": True},
        {"name": "wrong-key", "method": method, "url": url, "header": header, "body": body, "secret": "another-synthetic-only-key", "expectedContextAccepted": False},
        {"name": "method-changed", "method": "POST", "url": url, "header": header, "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": False},
        {"name": "listener-changed", "method": method, "url": url.replace(":18767", ":18443"), "header": header, "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": False},
        {"name": "query-changed", "method": method, "url": url.replace("platform=android", "platform=google"), "header": header, "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": False},
        {"name": "nonce-changed", "method": method, "url": url, "header": header.replace("synthetic-nonce", "changed-nonce"), "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": False},
        {"name": "missing-header", "method": method, "url": url, "header": "", "body": body, "secret": SYNTHETIC_SECRET, "expectedContextAccepted": False},
        {"name": "body-changed-context-only", "method": method, "url": url, "header": header, "body": '{"result":"OK","config":{"synthetic_flag":true}}\n', "secret": SYNTHETIC_SECRET, "expectedContextAccepted": True},
    ]
    for sample in samples:
        if verify_context(sample["method"], sample["url"], sample["header"], sample["secret"]) != sample["expectedContextAccepted"]:
            raise AssertionError("synthetic signature context expectation differs")
        sample["actualAndroidSdkExecutionObserved"] = False
        (output / (sample["name"] + ".json")).write_bytes((json.dumps(sample, indent=2) + "\n").encode("utf-8"))
    manifest = {"schemaVersion": 1, "kind": "seraph-android-sdk-synthetic-context-fixtures", "algorithm": "HmacSHA1 / Base64 / SDK raw-query base string",
                "sampleCount": len(samples), "nativeSdkExecutionTested": False, "liveRequestsSent": False, "accountsCreated": False,
                "secretIsPublicDisposableSyntheticTestText": True, "newUidSuccessFabricated": False,
                "bodyIntegrityClaimed": False, "bodyNote": "The inspected onPostRequest signs request context plus header parameters. This fixture evaluator never equates that with validation of response body bytes; changed-body context still matches.",
                "validBaseString": base_string(method, url, parameters), "files": {p.name: {"bytes": p.stat().st_size, "sha256": hashlib.sha256(p.read_bytes()).hexdigest()} for p in output.glob("*.json")}}
    (output / "manifest.json").write_bytes((json.dumps(manifest, indent=2) + "\n").encode("utf-8"))
    return manifest


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    print(json.dumps(generate(args.output), indent=2))
