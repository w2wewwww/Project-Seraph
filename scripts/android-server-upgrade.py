"""Phone-local Seraph upgrade control. No third-party Python modules required."""
import argparse
import base64
from contextlib import contextmanager
import datetime as dt
import hashlib
import ipaddress
import json
import os
from pathlib import Path, PurePosixPath
import re
import shlex
import subprocess
import tarfile
import time
import urllib.error
import urllib.parse
import urllib.request
import uuid
import zipfile

PACKAGE = "org.seraph.manager"
SERVER = "/data/user/0/" + PACKAGE + "/files/seraph-server"
STATE = "/data/adb/seraph/native-host"
MODULE = "/data/adb/modules/seraph_native_host"
HELPER_SHA = "049491e2b4cc0a6c913d3920cb90b8c94c9e8ca96c0ee92818293304973bfb1b"
SHA = re.compile(r"^[0-9a-f]{64}$")
ROLES = {"game": "lilypad-android-arm64", "admin": "seraph-admin-android-arm64",
         "supervisor": "seraph-supervisor-android-arm64", "postgres": "postgres",
         "broker": "seraph-resource-daemon-android-arm64"}


class UpgradeError(RuntimeError):
    pass


def require(value, code):
    if not value:
        raise UpgradeError(code)


def file_hash(path):
    with Path(path).open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()


def write_json(path, value):
    path = Path(path)
    path.parent.mkdir(parents=True, exist_ok=True)
    temporary = path.with_name(path.name + "." + uuid.uuid4().hex + ".tmp")
    try:
        temporary.write_text(json.dumps(value, indent=2) + "\n", encoding="utf-8")
        os.replace(temporary, path)
    finally:
        temporary.unlink(missing_ok=True)


def event(phase, **fields):
    print(json.dumps({"event": "progress", "phase": phase, **fields}), flush=True)


def asset_inputs(revision):
    fields = revision.strip().split("-")
    require(len(fields) in (8, 13) and re.fullmatch(r"\d+\.\d+\.\d+", fields[0])
            and fields[1].isdecimal() and all(SHA.fullmatch(s) for s in fields[2:]),
            "invalid-manager-asset-revision")
    names = (("managerVersion", "versionCode", "manager", "backend", "androidSdk",
              "resourceBroker", "runtime", "master") if len(fields) == 8 else
             ("managerVersion", "versionCode", "manager", "updateCore", "registry", "adapterIndex",
              "apkSig", "backend", "androidSdk", "resourceBroker", "runtime", "master", "clientTemplate"))
    return dict(zip(names, fields))


def apk_details(path):
    with zipfile.ZipFile(path) as archive:
        names = archive.namelist()
        require(len(names) == len(set(names)) and not any("\\" in n for n in names), "invalid-apk-members")
        backend = json.loads(archive.read("assets/backend-build.json"))
        require(backend.get("kind") == "seraph-manager-backend" and backend.get("sdkAdapter") == "android",
                "apk-is-not-unified-android-manager")
        require(SHA.fullmatch(backend["sharedBackend"]["fingerprint"]), "invalid-apk-backend-fingerprint")
        def member_hash(name):
            with archive.open(name) as stream:
                return hashlib.file_digest(stream, "sha256").hexdigest()
        hashes = {}
        for role, name in ROLES.items():
            member = "assets/resource/" + name if role == "broker" else "lib/arm64-v8a/" + name
            hashes[role] = member_hash(member)
            if role in ("game", "admin", "supervisor"):
                expected = backend["artifacts"][name]["sha256"]
                require(hashes[role] == expected and member_hash("assets/bin/" + name) == expected,
                        "apk-backend-member-hash-mismatch")
        require(member_hash("lib/arm64-v8a/libseraph-ksud.so") == HELPER_SHA, "apk-root-helper-mismatch")
        return {"backend": backend, "hashes": hashes, "hostHash": member_hash("assets/ksu-host/host.sh")}


def validate_tar(path):
    with tarfile.open(path, "r:") as archive:
        members = archive.getmembers()
        names = set()
        for member in members:
            name = PurePosixPath(member.name)
            require(not name.is_absolute() and ".." not in name.parts and name.parts
                    and (name.parts[0] == "pg" or str(name).startswith("instance/")), "unsafe-backup-member")
            require(not member.isdev() and not member.isfifo(), "unsupported-backup-member")
            if member.issym() or member.islnk():
                target = PurePosixPath(member.linkname)
                require(not target.is_absolute() and ".." not in target.parts, "external-backup-link")
            names.add(str(name))
        require("pg/data/PG_VERSION" in names and "pg/data/global/pg_control" in names,
                "incomplete-postgres-backup")
        require("instance/lilypad/config.android-test.yaml" in names
                and "instance/private/db-password" in names, "incomplete-configuration-backup")
        return len(members)


def compare_snapshots(before, after):
    old_accounts, new_accounts = set(before["accounts"]), set(after["accounts"])
    require(old_accounts <= new_accounts, "previous-phone-account-missing")
    return {"allPreviousAccountsPresent": True, "countsExactlyMatch": before["counts"] == after["counts"],
            "allStorageDigestsExactlyMatch": before["digests"] == after["digests"],
            "changedStorageTables": [k for k, v in before["digests"].items() if after["digests"].get(k) != v],
            "ordinaryTriggersEnabled": after["ordinaryTriggersEnabled"]}


def record_identity_matches(fields, meta, boot, expected_uid):
    return (len(fields) == 6 and fields[0] == str(meta.get("pid")) and fields[1] == boot
            and fields[2] == meta.get("ticks") and fields[3] == str(expected_uid)
            and fields[4] == meta.get("exe") and fields[5] == meta.get("inode")
            and meta.get("uids") == [expected_uid] * 4
            and meta.get("cgroup") in ("/", "/system/uid_" + str(expected_uid)))


class Device:
    def __init__(self, adb, serial, private):
        self.adb = str(adb)
        self.private = Path(private)
        self.private.mkdir(parents=True, exist_ok=True)
        devices = self.run("devices").decode().splitlines()[1:]
        pairs = [line.split()[:2] for line in devices if line.strip()]
        if serial:
            require([serial, "device"] in pairs, "selected-adb-device-not-online")
        else:
            online = [p[0] for p in pairs if len(p) == 2 and p[1] == "device"]
            require(len(online) == 1, "select-one-online-device-with-Serial")
            serial = online[0]
        self.serial = serial
        self.info = self.package_info()
        self.refresh_helper()

    def run(self, *args, stdin=None, timeout=30, check=True):
        prefix = [self.adb] + (["-s", self.serial] if hasattr(self, "serial") else [])
        try:
            result = subprocess.run(prefix + list(args), input=stdin, capture_output=True, timeout=timeout)
        except (OSError, subprocess.TimeoutExpired):
            raise UpgradeError("adb-command-unavailable-or-timeout") from None
        if check:
            require(result.returncode == 0, "adb-command-failed")
            return result.stdout
        return result

    def package_info(self):
        paths = self.run("shell", "pm", "path", PACKAGE).decode().splitlines()
        require(len(paths) == 1 and paths[0].startswith("package:/data/app/") and paths[0].endswith("/base.apk"),
                "installed-manager-is-required")
        apk = paths[0][8:]
        require(re.fullmatch(r"/[A-Za-z0-9_./=+~-]+", apk), "unexpected-installed-manager-path")
        output = self.run("shell", "dumpsys", "package", PACKAGE).decode(errors="replace")
        code, name = re.search(r"\bversionCode=(\d+)\b", output), re.search(r"\bversionName=([^\s]+)", output)
        uid = re.search(r"^package:" + re.escape(PACKAGE) + r"\s+uid:(\d+)\s*$",
                        self.run("shell", "pm", "list", "packages", "-U", PACKAGE).decode(), re.M)
        require(code and name and uid, "manager-package-metadata-unavailable")
        return {"apkPath": apk, "native": str(PurePosixPath(apk).parent / "lib/arm64"),
                "versionCode": int(code[1]), "versionName": name[1], "uid": int(uid[1])}

    def refresh_helper(self):
        self.info = self.package_info()
        self.helper = self.info["native"] + "/libseraph-ksud.so"
        raw = self.run("shell", "sha256sum", self.helper).decode().split()
        require(raw and raw[0] == HELPER_SHA, "installed-root-helper-not-pinned")
        require(self.root("id -u").strip() == b"0", "phone-kernelsu-root-unavailable")

    def root(self, script, timeout=30):
        raw = self.run("shell", "-T", self.helper, "debug", "su", "--global-mnt",
                       stdin=(script + "\nexit\n").encode(), timeout=timeout)
        require(len(raw) <= 16 * 1024 * 1024, "root-read-limit-exceeded")
        return raw

    def text(self, script, timeout=30):
        return self.root(script, timeout).decode().strip().replace("\r", "")

    def read(self, path):
        return self.text("test -f " + shlex.quote(path) + " && test ! -L " + shlex.quote(path)
                         + " && head -c 4194305 " + shlex.quote(path))

    def trusted(self, path):
        q = shlex.quote(path)
        return self.text("test -f " + q + " && test ! -L " + q
                         + " && test \"$(stat -c '%u:%g:%a' " + q + ")\" = 0:0:600 && cat " + q)

    def pull_apk(self, destination):
        destination = Path(destination)
        self.run("pull", self.info["apkPath"], str(destination), timeout=90)
        expected = self.text("sha256sum " + shlex.quote(self.info["apkPath"])).split()[0]
        require(file_hash(destination) == expected, "installed-apk-copy-hash-mismatch")
        return expected

    @contextmanager
    def forward(self, remote):
        local = self.run("forward", "tcp:0", "tcp:" + str(remote)).decode().strip()
        require(local.isdecimal() and 0 < int(local) < 65536, "invalid-dynamic-adb-forward")
        try:
            yield int(local)
        finally:
            self.run("forward", "--remove", "tcp:" + local)

    def http(self, remote, route, token=None, limit=1024 * 1024):
        with self.forward(remote) as local:
            request = urllib.request.Request(f"http://127.0.0.1:{local}{route}", method="GET")
            if token:
                request.add_header("X-Admin-Token", token)
            try:
                with urllib.request.urlopen(request, timeout=30) as response:
                    data = response.read(limit + 1)
                    require(len(data) <= limit, "http-response-limit-exceeded")
                    return response.status, response.headers, data
            except (urllib.error.URLError, TimeoutError, OSError):
                raise UpgradeError("phone-http-not-ready") from None

    def lifecycle(self, action):
        for attempt in range(2):
            command = str(uuid.uuid4())
            self.run("shell", "am", "start", "-n", PACKAGE + "/.ManagerActivity")
            response = self.text("am start-foreground-service -n " + PACKAGE + "/.NativeServerService -a "
                                 + PACKAGE + (".START_NATIVE" if action == "start" else ".STOP_NATIVE")
                                 + " --es command_id " + command)
            require("Error:" not in response and "Exception" not in response, "manager-service-command-rejected")
            deadline = time.monotonic() + (190 if action == "start" else 300)
            last_state = None
            dead_checks = 0
            while time.monotonic() < deadline:
                try:
                    status = json.loads(self.read(SERVER + "/run/manager-status.json"))
                except (UpgradeError, ValueError):
                    status = {}
                if status.get("schemaVersion") == 2 and status.get("commandId") == command and status.get("action") == action:
                    state = status.get("state")
                    if state != last_state:
                        event(action, state=state, attempt=attempt + 1)
                        last_state = state
                    if state == ("ready" if action == "start" else "stopped") and not status.get("error"):
                        return state
                    if state == "reboot-required":
                        return state
                    if state in ("failed", "interrupted"):
                        break
                    pid = status.get("controllerPid")
                    if isinstance(pid, int) and pid > 0:
                        live = self.text(f"if [ -e /proc/{pid}/exe ]; then tr '\\000' '\\n' < /proc/{pid}/cmdline | head -n 1; fi")
                        dead_checks = dead_checks + 1 if live not in (PACKAGE, PACKAGE + ":native_service") else 0
                        if dead_checks >= 3:
                            break
                time.sleep(.5)
        raise UpgradeError("manager-current-command-not-confirmed")

    def stopped(self, expected_host):
        script = STATE + "/control-host.sh"
        require(self.text("sha256sum " + script).split()[0] == expected_host, "stop-verifier-does-not-match-installed-apk")
        output = self.text("/system/bin/sh " + script + " " + MODULE + " " + STATE + " --verify-stopped")
        require(output == "0|stopped|services stopped", "independent-stop-verification-failed")

    def critical_files(self):
        paths = [SERVER + "/instance/" + f for f in (
            "lilypad/config.android-test.yaml", "private/db-password", "private/admin-token", "private/sdk-gateway.json")]
        script = "set -e\n" + "\n".join("test -f " + shlex.quote(p) + " && test ! -L " + shlex.quote(p)
                                             + "; sha256sum " + shlex.quote(p) for p in paths)
        script += "\nif [ -d " + SERVER + "/instance/private/signing ]; then find " + SERVER
        script += "/instance/private/signing -type f -name '*.pem' -exec sha256sum {} \\;; fi"
        result = {}
        for line in self.text(script).splitlines():
            sha, path = line.split(None, 1)
            require(SHA.fullmatch(sha) and path.startswith(SERVER + "/instance/"), "unexpected-config-hash-output")
            result[path.removeprefix(SERVER + "/instance/")] = sha
        require(len(result) >= 4, "incomplete-critical-file-fingerprints")
        return result

    def snapshot(self):
        config = self.read(SERVER + "/instance/lilypad/config.android-test.yaml")
        match = re.search(r'^\s*dsn:\s*"([^"\r\n]+)"\s*$', config, re.M)
        require(match, "phone-config-dsn-unavailable")
        uri = urllib.parse.urlsplit(match[1])
        query = urllib.parse.parse_qs(uri.query)
        database, username = uri.path.removeprefix("/"), urllib.parse.unquote(uri.username or "")
        require(uri.scheme == "postgres" and query.get("host") == [SERVER + "/run"]
                and query.get("port") == ["15432"] and not uri.hostname
                and re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]{0,62}", database)
                and re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]{0,62}", username), "phone-database-route-not-owned")
        tables = ("accounts", "credentials", "platform_requestor_bindings", "gems", "user_state",
                  "user_state_tokens", "gem_transactions", "player_data_history", "request_results", "registration_gift_grants")
        parts = [f"SELECT '{table}' name,count(*) count,md5(coalesce(string_agg(to_jsonb(t)::text,E'\\n' ORDER BY to_jsonb(t)::text),'')) digest FROM public.{table} t" for table in tables]
        sql = "SET statement_timeout='60s'; BEGIN TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY;\n"
        sql += "WITH metrics AS (" + " UNION ALL ".join(parts) + ") "
        sql += "SELECT jsonb_build_object('accounts',(SELECT coalesce(jsonb_agg(user_id::text ORDER BY user_id),'[]'::jsonb) FROM accounts),"
        sql += "'counts',(SELECT jsonb_object_agg(name,count) FROM metrics),"
        sql += "'digests',(SELECT jsonb_object_agg(name,digest) FROM metrics),"
        sql += "'ordinaryTriggersEnabled',NOT EXISTS(SELECT 1 FROM pg_trigger g JOIN pg_class c ON c.oid=g.tgrelid JOIN pg_namespace n ON n.oid=c.relnamespace WHERE n.nspname='public' AND NOT g.tgisinternal AND g.tgenabled<>'O')); COMMIT;"
        script = "set -e\nexport LD_LIBRARY_PATH=" + shlex.quote(SERVER + "/lib") + "\n"
        script += "export SERAPH_SHMEM_DIR=/data/user/0/" + PACKAGE + "/files/s\n"
        script += "export PGPASSWORD=\"$(cat " + SERVER + "/instance/private/db-password)\"\n"
        script += "export PGCONNECT_TIMEOUT=5\nexport PGOPTIONS='-c default_transaction_read_only=on'\n"
        script += shlex.quote(self.info["native"] + "/psql") + " -X -qAt -v ON_ERROR_STOP=1 -h " + shlex.quote(SERVER + "/run")
        script += " -p 15432 -U " + shlex.quote(username) + " -d " + shlex.quote(database) + " <<'SERAPH_UPGRADE_READ_ONLY_SQL'\n"
        script += sql + "\nSERAPH_UPGRADE_READ_ONLY_SQL\n"
        result = json.loads(self.text(script, timeout=90))
        require(result["ordinaryTriggersEnabled"], "phone-database-trigger-protection-disabled")
        return result

    def export_save(self, destination):
        token = self.read(SERVER + "/instance/private/admin-token").strip()
        require(0 < len(token) < 4096 and "\n" not in token, "invalid-private-admin-token")
        _, _, data = self.http(18443, "/api/admin/save/export", token=token, limit=256 * 1024 * 1024)
        archive = json.loads(data)
        require(archive.get("format") == "lilypad-export/1", "unexpected-save-export-format")
        Path(destination).write_bytes(data)
        return {"bytes": len(data), "sha256": file_hash(destination)}

    def cold_backup(self, destination, expected_host):
        self.stopped(expected_host)
        remote = "/data/local/tmp/seraph-phone-upgrade-" + uuid.uuid4().hex
        archive = remote + "/state.tar"
        try:
            script = "set -e\ntest ! -e " + remote + "\nmkdir -m 770 " + remote + "\nchown 0:2000 " + remote + "\n"
            script += "test -d " + SERVER + "/pg/data/pg_tblspc\n"
            script += "test -z \"$(ls -A " + SERVER + "/pg/data/pg_tblspc)\"\n"
            script += "umask 077\ntar -cf " + archive + " -C " + SERVER
            script += " pg instance/lilypad instance/private instance/state instance/instance.json\n"
            script += "chown 0:2000 " + archive + "\nchmod 640 " + archive + "\nsha256sum " + archive + "\n"
            expected = self.text(script, timeout=180).split()[0]
            self.run("pull", archive, str(destination), timeout=180)
            require(file_hash(destination) == expected, "cold-backup-transfer-hash-mismatch")
            members = validate_tar(destination)
            self.stopped(expected_host)
            return {"sha256": expected, "bytes": Path(destination).stat().st_size, "members": members,
                    "allPhoneDatabasesIncluded": True, "createdWithPostgresStopped": True}
        finally:
            require(re.fullmatch(r"/data/local/tmp/seraph-phone-upgrade-[0-9a-f]{32}", remote), "unexpected-remote-cleanup-path")
            self.root("rm -f " + archive + "\nrmdir " + remote + " 2>/dev/null || true")

    def metadata(self, pid):
        require(isinstance(pid, int) and pid > 0, "invalid-worker-pid")
        prefix = f"/proc/{pid}"
        script = f"set -e\ntest -e {prefix}/exe\n"
        script += f"printf 'exe='; readlink {prefix}/exe\nprintf 'inode='; stat -L -c '%d:%i' {prefix}/exe\n"
        script += f"printf 'ticks='; sed 's/^.*) //' {prefix}/stat | awk '{{print $20}}'\n"
        script += f"printf 'uids='; awk '/^Uid:/ {{print $2,$3,$4,$5}}' {prefix}/status\n"
        script += f"printf 'cgroup='; sed -n 's/^0:://p' {prefix}/cgroup\n"
        script += f"printf 'argv='; base64 {prefix}/cmdline | tr -d '\\n'; printf '\\n'\n"
        script += f"printf 'sockets='; for f in {prefix}/fd/*; do readlink \"$f\" 2>/dev/null || true; done | grep '^socket:' | tr '\\n' ' '; printf '\\n'\n"
        values = dict(line.split("=", 1) for line in self.text(script).splitlines())
        values.update(pid=pid, uids=[int(v) for v in values["uids"].split()],
                      argv=base64.b64decode(values["argv"]).rstrip(b"\0").decode().split("\0"),
                      sockets=set(re.findall(r"socket:\[(\d+)\]", values["sockets"])))
        return values

    def ready(self, details):
        boot = self.text("cat /proc/sys/kernel/random/boot_id")
        host = self.trusted(STATE + "/host.identity").split("|")
        require(len(host) == 2 and host[1] == details["hostHash"] and host[0].isdecimal(), "running-host-requires-reboot")
        host_meta = self.metadata(int(host[0]))
        require(host_meta["uids"] == [0] * 4 and host_meta["cgroup"] in ("/", "/system/uid_0")
                and host_meta["exe"] in ("/system/bin/sh", "/system/bin/mksh")
                and host_meta["argv"] in ([MODULE + "/host.sh", MODULE, STATE],
                                         ["/system/bin/sh", MODULE + "/host.sh", MODULE, STATE]), "untrusted-host-worker")
        workers = {}
        for role, name in ROLES.items():
            marker = self.trusted(STATE + "/" + role + ".pid")
            require(marker.isdecimal(), "invalid-role-pid-marker")
            pid = int(marker)
            meta = self.metadata(pid)
            record = self.trusted(STATE + f"/processes/{role}-{pid}.identity").split("|")
            uid = self.info["uid"] if role == "postgres" else 0
            require(record_identity_matches(record, meta, boot, uid), "worker-six-field-identity-mismatch")
            expected_exe = STATE + "/runtime/" + name if role == "broker" else self.info["native"] + "/" + name
            require(meta["exe"] == expected_exe, "worker-executable-not-current-manager")
            expected_args = {"game": ("-config", SERVER + "/instance/lilypad/config.android-test.yaml"),
                             "admin": ("-config", SERVER + "/instance/lilypad/config.android-test.yaml"),
                             "supervisor": ("-config", SERVER + "/instance/lilypad/config.android-test.yaml"),
                             "postgres": ("-D", SERVER + "/pg/data"),
                             "broker": ("-config", STATE + "/resource-broker.json")}[role]
            key, value = expected_args
            require(meta["argv"].count(key) == 1 and meta["argv"].index(key) + 1 < len(meta["argv"])
                    and meta["argv"][meta["argv"].index(key) + 1] == value, "worker-configuration-arguments-mismatch")
            actual = self.text(f"sha256sum /proc/{pid}/exe").split()[0]
            require(actual == details["hashes"][role], "live-worker-binary-hash-mismatch")
            again = self.metadata(pid)
            require(all(meta[k] == again[k] for k in ("exe", "ticks", "inode", "uids", "argv")), "worker-identity-changed-during-probe")
            workers[role] = {"pid": pid, "hashVerified": True, "sixFieldIdentityVerified": True, "meta": meta}
        tcp = self.text("cat /proc/net/tcp /proc/net/tcp6").splitlines()
        for port, role in ((18443, "game"), (18767, "admin")):
            matches = []
            for line in tcp:
                fields = line.split()
                if len(fields) < 10 or fields[3] != "0A" or ":" not in fields[1]:
                    continue
                address, raw_port = fields[1].split(":")
                if int(raw_port, 16) != port:
                    continue
                raw = bytes.fromhex(address)
                raw = b"".join(raw[i:i + 4][::-1] for i in range(0, len(raw), 4))
                require(ipaddress.ip_address(raw).is_loopback and fields[9] in workers[role]["meta"]["sockets"],
                        "business-port-not-owned-by-expected-worker")
                matches.append(fields[9])
            require(matches, "expected-business-listener-missing")
        version = json.loads(self.text(f"/proc/{workers['game']['pid']}/exe -version"))
        expected = details["backend"]
        require(version["sourceFingerprint"] == expected["sharedBackend"]["fingerprint"]
                and version["version"] == expected["version"], "live-binary-version-mismatch")
        for route in ("/healthz", "/readyz"):
            status, headers, body = self.http(18443, route)
            require(status == 200 and body.strip() == b"ok" and headers.get("X-Lilypad-Source") == version["sourceFingerprint"]
                    and headers.get("X-Lilypad-Version") == version["version"], "live-health-source-or-version-mismatch")
        status, _, body = self.http(18767, "/api/health")
        health = json.loads(body)
        require(status == 200 and all(health.get(k) is True for k in ("ok", "bridgeReady", "lilypadReady")), "android-sdk-admin-not-ready")
        return {"ready": True, "version": version["version"], "sourceFingerprint": version["sourceFingerprint"],
                "workers": {role: {k: v for k, v in row.items() if k != "meta"} for role, row in workers.items()},
                "hostVerified": True, "businessListenersOwned": True, "ownDynamicForwardsRemoved": True}

    def reboot_and_start(self):
        event("reboot")
        self.run("reboot")
        deadline = time.monotonic() + 240
        while time.monotonic() < deadline:
            try:
                if self.run("shell", "getprop", "sys.boot_completed", timeout=10).strip() == b"1":
                    self.refresh_helper()
                    return self.lifecycle("start")
            except UpgradeError:
                pass
            time.sleep(2)
        raise UpgradeError("reboot-reconnect-or-phone-unlock-required")

    def install(self, apk, downgrade=False):
        args = ["install", "-r"] + (["-d"] if downgrade else []) + [str(apk)]
        result = self.run(*args, timeout=240, check=False)
        if result.returncode != 0 and downgrade:
            remote = "/data/local/tmp/seraph-phone-rollback-" + uuid.uuid4().hex + ".apk"
            try:
                self.run("push", str(apk), remote, timeout=120)
                require(self.text("sha256sum " + remote).split()[0] == file_hash(apk), "rollback-apk-transfer-hash-mismatch")
                output = self.text("pm install -r -d " + remote, timeout=180)
                require(output.strip() == "Success", "root-package-rollback-failed")
            finally:
                self.root("rm -f " + remote)
        else:
            require(result.returncode == 0 and b"Success" in result.stdout, "manager-package-install-failed")
        self.refresh_helper()
        require(self.text("sha256sum " + shlex.quote(self.info["apkPath"])).split()[0] == file_hash(apk),
                "installed-manager-apk-hash-mismatch")


def inspect(device, desired):
    path = device.private / "previous-manager.apk"
    sha = device.pull_apk(path)
    details = apk_details(path)
    inputs_current = False
    try:
        revision = device.read(SERVER + "/.asset-version")
        actual = asset_inputs(revision)
        with zipfile.ZipFile(path) as archive:
            require(revision.encode() in archive.read("classes.dex"), "installed-manager-asset-marker-not-in-apk")
        require(actual["managerVersion"] == device.info["versionName"] and int(actual["versionCode"]) == device.info["versionCode"],
                "manager-asset-version-not-installed-package")
        current = all(actual.get(k) == v for k, v in desired["inputs"].items())
        require(details["backend"]["sharedBackend"]["fingerprint"] == desired["inputs"]["backend"], "installed-backend-is-outdated")
        if desired.get("artifacts"):
            for role in ("game", "admin", "supervisor"):
                require(details["hashes"][role] == desired["artifacts"][ROLES[role]]["sha256"], "installed-backend-artifact-is-outdated")
        require(current, "installed-manager-inputs-are-outdated")
        inputs_current = True
        runtime = device.ready(details)
    except (UpgradeError, ValueError, KeyError):
        current, runtime = False, {"ready": False}
    result = {"serial": device.serial, "current": current, "inputsCurrent": inputs_current, "runtime": runtime, "versionCode": device.info["versionCode"],
              "versionName": device.info["versionName"], "previousApk": str(path), "previousApkSha256": sha,
              "previousHostHash": details["hostHash"], "rootVerified": True}
    write_json(device.private / "inspection.json", result)
    return result


class Upgrade:
    def __init__(self, device, request):
        self.device, self.request = device, request
        self.root = Path(request["runDirectory"])
        self.receipt = self.root / "receipt.json"
        self.state = {"schemaVersion": 1, "status": "preparing", "serial": device.serial,
                      "sharedBackend": request["desired"]["inputs"]["backend"], "databaseBackupRestored": False,
                      "pcServiceTouched": False, "historicalRepairsExecuted": False}

    def phase(self, phase, **values):
        self.state.update(phase=phase, **values, updatedUtc=dt.datetime.now(dt.timezone.utc).isoformat())
        write_json(self.receipt, self.state)
        event(phase)

    def finish(self, details, before, critical):
        actual = self.device.ready(details)
        require(self.device.critical_files() == critical, "phone-configuration-or-keys-changed")
        after = self.device.snapshot()
        write_json(self.device.private / "after-snapshot.json", after)
        comparison = compare_snapshots(before, after)
        require(comparison["ordinaryTriggersEnabled"], "phone-database-trigger-protection-disabled")
        self.phase("complete", status="complete", ready=True, runtime=actual, dataComparison=comparison,
                   configurationAndKeysPreserved=True, installedApkSha256=file_hash(self.request["candidate"]["apk"]),
                   managerVersion=self.device.info["versionName"], managerVersionCode=self.device.info["versionCode"])
        return self.state

    def run(self):
        candidate = self.request["candidate"]
        require(file_hash(candidate["apk"]) == candidate["sha256"], "candidate-apk-changed-after-verification")
        details = apk_details(candidate["apk"])
        require(details["backend"]["sharedBackend"]["fingerprint"] == self.request["desired"]["inputs"]["backend"],
                "candidate-backend-does-not-match-current-source")
        previous = self.device.private / "previous-manager.apk"
        inspection = json.loads((self.device.private / "inspection.json").read_text())
        require(file_hash(previous) == inspection["previousApkSha256"] and self.device.pull_apk(self.device.private / "previous-confirmation.apk") == inspection["previousApkSha256"],
                "installed-manager-changed-during-build")
        require(candidate["versionCode"] > self.device.info["versionCode"], "candidate-version-code-must-increase")
        stopped, installed = False, False
        try:
            self.phase("baseline")
            try:
                self.device.ready(apk_details(previous))
            except UpgradeError:
                require(self.device.lifecycle("start") == "ready", "previous-manager-start-needs-reboot")
                self.device.ready(apk_details(previous))
            before = self.device.snapshot()
            critical = self.device.critical_files()
            write_json(self.device.private / "before-snapshot.json", before)
            write_json(self.device.private / "before-critical-files.json", critical)
            # Full cold PostgreSQL backup covers every account; save export is an
            # additional human-usable archive for the usual single-account phone.
            if len(before["accounts"]) == 1:
                self.state["saveExport"] = self.device.export_save(self.device.private / "before-save-export.json")
            self.phase("stop")
            stopped = True  # A failed acknowledgement can still have stopped the host.
            require(self.device.lifecycle("stop") == "stopped", "phone-stop-not-acknowledged")
            self.device.stopped(inspection["previousHostHash"])
            self.phase("backup")
            self.state["coldBackup"] = self.device.cold_backup(self.device.private / "phone-state.tar", inspection["previousHostHash"])
            require(file_hash(candidate["apk"]) == candidate["sha256"], "candidate-apk-changed-before-install")
            self.phase("install", previousApkSha256=inspection["previousApkSha256"], candidate=candidate)
            installed = True  # Includes an install committed before an ADB disconnect.
            self.device.install(candidate["apk"])
            self.phase("start")
            state = self.device.lifecycle("start")
            if state == "reboot-required":
                if not self.request.get("rebootIfRequired"):
                    self.phase("reboot-required", status="reboot-required", ready=False)
                    return self.state
                require(self.device.reboot_and_start() == "ready", "new-host-not-ready-after-reboot")
            self.phase("verify")
            return self.finish(details, before, critical)
        except Exception as exc:
            original = str(exc) if isinstance(exc, UpgradeError) else "upgrade-operation-failed"
            self.phase("recover", status="failed", error=original)
            recovery = {"attempted": stopped, "oldApkRestored": False, "oldServiceReady": False,
                        "databaseBackupRestored": False, "latestPhoneDataKept": True}
            if stopped:
                try:
                    if installed:
                        require(self.device.lifecycle("stop") == "stopped", "recovery-stop-not-confirmed")
                        self.device.stopped(details["hostHash"])
                        self.device.install(previous, downgrade=True)
                        recovery["oldApkRestored"] = True
                    require(self.device.lifecycle("start") == "ready", "previous-manager-recovery-needs-reboot")
                    self.device.ready(apk_details(previous))
                    recovery["oldServiceReady"] = True
                except Exception:
                    recovery["error"] = "automatic-package-recovery-unconfirmed-see-private-backups"
            self.phase("failed", status="failed", recovery=recovery)
            raise UpgradeError(original) from None

    def resume(self):
        state = json.loads(self.receipt.read_text())
        require(state.get("status") in ("reboot-required", "failed") and state.get("serial") == self.device.serial,
                "no-pending-reboot-upgrade-to-resume")
        require(state["sharedBackend"] == self.request["desired"]["inputs"]["backend"], "pending-upgrade-source-is-outdated")
        self.state = state
        candidate = state["candidate"]
        require(file_hash(candidate["apk"]) == candidate["sha256"], "pending-candidate-apk-changed")
        require(self.device.text("sha256sum " + shlex.quote(self.device.info["apkPath"])).split()[0] == candidate["sha256"],
                "pending-upgrade-manager-package-changed")
        self.request["candidate"] = candidate
        current = self.device.lifecycle("start")
        if current == "reboot-required":
            if not self.request.get("rebootIfRequired"):
                return self.state
            current = self.device.reboot_and_start()
        require(current == "ready", "phone-reboot-and-unlock-still-required")
        before = json.loads((self.device.private / "before-snapshot.json").read_text())
        critical = json.loads((self.device.private / "before-critical-files.json").read_text())
        return self.finish(apk_details(candidate["apk"]), before, critical)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--request", required=True, type=Path)
    parser.add_argument("--action", required=True, choices=("inspect", "deploy", "resume", "ensure"))
    args = parser.parse_args()
    request = json.loads(args.request.read_text(encoding="utf-8-sig"))
    try:
        device = Device(request["adb"], request.get("serial", ""), Path(request["runDirectory"]) / "private")
        if args.action == "inspect":
            result = inspect(device, request["desired"])
            write_json(Path(request["runDirectory"]) / "inspection.json", result)
        elif args.action == "ensure":
            inspection = json.loads((device.private / "inspection.json").read_text())
            require(inspection["inputsCurrent"], "installed-manager-inputs-are-outdated")
            require(device.lifecycle("start") == "ready", "current-manager-start-needs-reboot")
            result = {"current": True, "deployed": False, "runtime": device.ready(apk_details(device.private / "previous-manager.apk")),
                      "managerVersion": device.info["versionName"], "managerVersionCode": device.info["versionCode"]}
            write_json(Path(request["runDirectory"]) / "receipt.json", result)
        else:
            operation = Upgrade(device, request)
            result = operation.resume() if args.action == "resume" else operation.run()
        print(json.dumps({"event": "result", **result}), flush=True)
        return 2 if result.get("status") == "reboot-required" else 0
    except Exception as exc:
        code = str(exc) if isinstance(exc, UpgradeError) else "phone-upgrade-read-or-operation-failed"
        print(json.dumps({"event": "error", "error": code, "credentialsPrinted": False}), flush=True)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
