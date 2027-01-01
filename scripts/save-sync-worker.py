"""USB coordinator for the authenticated PC/phone save-sync service."""
from __future__ import annotations

import argparse
import csv
import io
import json
import os
from pathlib import Path
import re
import subprocess
import time
import urllib.error
import urllib.request


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


class SyncWorker:
    def __init__(self, config: dict, command=None, request=None):
        self.config = config
        self.command = command or self._command
        self.request = request or self._request
        self.port = int(config["forwardPort"])
        if not 1024 <= self.port <= 65535 or not re.fullmatch(r"[A-Za-z0-9._:-]+", config["serial"]):
            raise ValueError("invalid USB coordinator configuration")
        if not re.fullmatch(r"[A-Za-z0-9_.-]+\.exe", config["pcGameExecutable"]):
            raise ValueError("invalid PC game executable")
        if config["phonePackage"] != "com.heavenburnsred.seraph":
            raise ValueError("unexpected phone save owner")

    @staticmethod
    def _command(args: list[str]) -> tuple[int, str]:
        completed = subprocess.run(args, capture_output=True, text=True, encoding="utf-8", errors="replace",
                                   timeout=15, creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        return completed.returncode, completed.stdout.strip()

    @staticmethod
    def _request(url: str, token: str, body=None) -> dict:
        headers = {"X-Admin-Token": token, "Accept": "application/json"}
        raw = None
        if body is not None:
            raw = json.dumps(body, separators=(",", ":")).encode()
            headers["Content-Type"] = "application/json"
        req = urllib.request.Request(url, data=raw, headers=headers)
        # Local loopback service; environment proxies must not receive its token.
        opener = urllib.request.build_opener(urllib.request.ProxyHandler({}), NoRedirect())
        try:
            with opener.open(req, timeout=40) as response:
                value = response.read(65537)
        except urllib.error.HTTPError as failure:
            value = failure.read(65537)
            data = json.loads(value)
            if isinstance(data.get("result"), dict):
                return {"ok": False, "result": data["result"]}
            raise RuntimeError(f"local service refused request (HTTP {failure.code})") from None
        if len(value) > 65536:
            raise RuntimeError("local sync response exceeds boundary")
        data = json.loads(value)
        if not isinstance(data, dict):
            raise RuntimeError("invalid local sync response")
        return data

    def adb(self, *args: str) -> tuple[int, str]:
        return self.command([self.config["adb"], "-s", self.config["serial"], *args])

    def clients_stopped(self) -> bool:
        code, output = self.command(["tasklist.exe", "/FI", "IMAGENAME eq " + self.config["pcGameExecutable"], "/FO", "CSV", "/NH"])
        if code != 0:
            return False
        for row in csv.reader(io.StringIO(output)):
            if row and row[0].lower() == self.config["pcGameExecutable"].lower():
                return False
        code, output = self.adb("shell", "pidof", self.config["phonePackage"])
        # pidof uses status 1 for no process. Anything else is uncertain.
        return code == 1 and not output

    def forward(self) -> bool:
        code, output = self.adb("forward", "--list")
        if code != 0:
            return False
        host = f"tcp:{self.port}"
        for line in output.splitlines():
            fields = line.split()
            if len(fields) == 3 and fields[1] == host:
                return fields == [self.config["serial"], host, "tcp:18443"]
        code, _ = self.adb("forward", "--no-rebind", host, "tcp:18443")
        return code == 0

    def credentials(self) -> tuple[str, str]:
        config = Path(self.config["pcConfiguration"]).read_text(encoding="utf-8-sig")
        matches = re.findall(r"(?m)^\s*adminToken:\s*(\"[^\"\r\n]*\"|'[^'\r\n]*'|[^#\r\n]+)\s*$", config)
        if len(matches) != 1:
            raise RuntimeError("local administration token is unavailable")
        token = matches[0].strip()
        if token.startswith('"'):
            token = json.loads(token)
        elif token.startswith("'"):
            token = token[1:-1].replace("''", "'")
        if len(token) < 16 or "\r" in token or "\n" in token:
            raise RuntimeError("local administration token is invalid")
        url = self.config["localUrl"]
        if not re.fullmatch(r"http://127\.0\.0\.1:[1-9][0-9]{0,4}", url):
            raise RuntimeError("local service must use the configured loopback endpoint")
        return url, token

    def step(self) -> dict:
        code, state = self.adb("get-state")
        if code != 0 or state != "device":
            return {"phase": "waiting-for-phone"}
        if not self.forward():
            return {"phase": "forward-unavailable"}
        if not self.clients_stopped():
            return {"phase": "waiting-for-games-to-exit"}
        url, token = self.credentials()
        status = self.request(url + "/api/admin/save-sync/status", token)
        if not status.get("ok"):
            return {"phase": "local-service-unavailable"}
        pair = status.get("config", {})
        if not pair.get("enabled"):
            return {"phase": "waiting-for-pairing"}
        if pair.get("peerUrl") != f"http://127.0.0.1:{self.port}":
            return {"phase": "manual-peer-configuration"}
        # A game may start while configuration is being read.
        if not self.clients_stopped():
            return {"phase": "waiting-for-games-to-exit"}
        result = self.request(url + "/api/admin/save-sync/run", token, {})
        value = result.get("result", {})
        return {"phase": value.get("phase", "local-service-unavailable"), "message": value.get("message", "")}


def atomic_json(path: Path, value: dict):
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(path.name + f".{os.getpid()}.tmp")
    try:
        with temporary.open("x", encoding="utf-8") as stream:
            json.dump(value, stream, ensure_ascii=False, indent=2)
            stream.flush()
            os.fsync(stream.fileno())
        temporary.replace(path)
    finally:
        temporary.unlink(missing_ok=True)


def run():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--config", type=Path, required=True)
    parser.add_argument("--once", action="store_true")
    args = parser.parse_args()
    config = json.loads(args.config.read_text(encoding="utf-8-sig"))
    worker = SyncWorker(config)
    interval = int(config.get("intervalSeconds", 30))
    if not 5 <= interval <= 300:
        raise ValueError("invalid polling interval")
    lock = args.config.with_suffix(".lock").open("a+b")
    if os.name == "nt":
        import msvcrt
        lock.seek(0)
        if not lock.read(1):
            lock.write(b"0")
            lock.flush()
        lock.seek(0)
        try:
            msvcrt.locking(lock.fileno(), msvcrt.LK_NBLCK, 1)
        except OSError:
            return
    while True:
        try:
            result = worker.step()
        except Exception as failure:
            # Errors may originate in tools or HTTP; no credential/body is logged.
            result = {"phase": "unavailable", "errorType": type(failure).__name__}
        result["checkedAt"] = int(time.time() * 1000)
        result["transport"] = "usb-loopback"
        atomic_json(Path(config["statusFile"]), result)
        if args.once:
            print(json.dumps(result, ensure_ascii=False))
            return
        time.sleep(interval)


if __name__ == "__main__":
    run()
