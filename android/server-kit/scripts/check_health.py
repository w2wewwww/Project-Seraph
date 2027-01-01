#!/usr/bin/env python3
"""Read-only acceptance probe for an isolated server and client clock."""
from __future__ import annotations

import argparse
import json
from pathlib import Path
import urllib.error
import urllib.request

from prepare_instance import read_instance


def check(root: Path) -> dict:
    marker = read_instance(root)
    ports = marker["ports"]
    opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
    results = []
    for name, address, expect_json in (
        ("lilypad", f"http://127.0.0.1:{ports['game']}/readyz", False),
        ("admin", f"http://127.0.0.1:{ports['admin']}/api/health", True),
        ("client-clock", f"http://127.0.0.1:{ports['admin']}/api/client/server-clock", True),
    ):
        try:
            with opener.open(address, timeout=5) as response:
                raw = response.read(65537)
                if len(raw) > 65536:
                    raise ValueError("health response too large")
                if expect_json:
                    data = json.loads(raw)
                    valid = data.get("ok") is True and data.get("schemaVersion") == 1
                    if name == "admin":
                        valid = valid and data.get("lilypadReady") is True
                    if name == "client-clock":
                        valid = valid and type(data.get("realUnixMs")) is int and data["realUnixMs"] > 0 and type(data.get("nowUnixMs")) is int and data["nowUnixMs"] > 0 and "adminToken" not in data
                    if not valid:
                        raise ValueError("unexpected health schema")
                elif raw.strip() != b"ok":
                    raise ValueError("unexpected readiness response")
                results.append({"name": name, "ok": True})
        except (OSError, ValueError, urllib.error.URLError) as error:
            results.append({"name": name, "ok": False, "error": str(error)})
    return {"ok": all(result["ok"] for result in results), "instanceId": marker["instanceId"], "checks": results, "gameplayVerified": False, "saveWritesVerified": False}


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--instance", required=True, type=Path)
    args = parser.parse_args()
    result = check(args.instance)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    raise SystemExit(0 if result["ok"] else 1)
