"""Manage Seraph's per-UID local-service routing boundary.

Read the complete filter table before interpreting absence or ownership. Mutations
use one --noflush restore transaction per family, never -F. Installation failure
rolls back only this invocation's confirmed additions. Foreign references and
uncertain transaction outcomes are preserved and reported. Matching live rules
can be reused without stopping the coexistence process.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import re
import secrets
import shlex
import socket
import subprocess
import zipfile
from dataclasses import dataclass, field
from datetime import datetime, timezone
from pathlib import Path

PACKAGE = "com.heavenburnsred.seraph"
PORTS = (18443, 18767)
# Resource traffic follows the game's normal HTTPS stack, matching the Windows
# clientpatch. These names remain in records for diagnostics and migration of
# older installs, but they are never converted into firewall rules.
OFFICIAL_CDN_HOSTS = (
    "heaven-burns-red-assets.akamaized.net",
    "heaven-burns-red-assets-ap.akamaized.net",
    "heaven-burns-red-assets-kr.akamaized.net",
)
OFFICIAL_CDN_HOST = "heaven-burns-red-assets.akamaized.net"
FAMILIES = ("iptables", "ip6tables")


def validate_cdn_ips(values: list[str] | tuple[str, ...]) -> list[str]:
    result = []
    for value in values:
        if not re.fullmatch(r"(?:[0-9]{1,3}\.){3}[0-9]{1,3}", value):
            raise ValueError("Official CDN allowlist accepts IPv4 literals only")
        if any(int(part) > 255 for part in value.split(".")):
            raise ValueError("Official CDN allowlist contains an invalid IPv4 address")
        if value not in result:
            result.append(value)
    return result


def cdn_edge_networks(values: list[str] | tuple[str, ...]) -> list[str]:
    """Return the narrow /24 networks covering observed official CDN edges.

    Akamai can rotate the A record between nearby edge addresses between the
    host and Android resolvers.  Keeping individual /32 rules makes a valid
    official download fail closed on the next rotation; widening to the
    observed /24 still limits the clone UID to the edge network(s) returned by
    the official hostname and port 443.  The caller records the seed A
    records, while rule generation uses these explicit network prefixes.
    """
    networks = []
    for value in validate_cdn_ips(list(values)):
        prefix = ".".join(value.split(".")[:3]) + ".0/24"
        if prefix not in networks:
            networks.append(prefix)
    return networks


def resolve_official_cdn_ipv4() -> list[str]:
    addresses = []
    for host in OFFICIAL_CDN_HOSTS:
        try:
            records = socket.getaddrinfo(host, 443, socket.AF_INET, socket.SOCK_STREAM)
        except socket.gaierror:
            # A regional origin may be absent from a resolver's current view;
            # the other fixed official origins remain valid candidates.
            continue
        for _, _, _, _, sockaddr in records:
            if sockaddr[0] not in addresses:
                addresses.append(sockaddr[0])
    return validate_cdn_ips(addresses)


def expected_rules(binary: str, chain: str,
                   cdn_ips: list[str] | tuple[str, ...] = ()) -> list[str]:
    if binary == "iptables":
        # Returning from the owned chain leaves all other destinations to the
        # normal OUTPUT policy. This routes only the two local services and
        # deliberately leaves DNS, HTTPS, IPv6, UDP, and CDN traffic alone.
        return [f"-A {chain} -d 127.0.0.1/32 -p tcp -m tcp --dport {port} -j RETURN"
                for port in PORTS]
    if binary == "ip6tables":
        return []
    raise ValueError("Unsupported address family")


def owned_jump(uid: int, chain: str) -> str:
    return f"OUTPUT -m owner --uid-owner {uid} -j {chain}"


def package_uid(output: str) -> int:
    entries = []
    for line in output.splitlines():
        match = re.fullmatch(r"package:([^\s]+) uid:(\d+)", line.strip())
        if not match:
            raise RuntimeError("Package-manager UID output is not understood")
        entries.append((match.group(1), int(match.group(2))))
    own = [uid for name, uid in entries if name == PACKAGE]
    if len(own) != 1 or own[0] < 10000:
        raise RuntimeError("The exact coexistence package and application UID are required")
    if [name for name, uid in entries if uid == own[0]] != [PACKAGE]:
        raise RuntimeError("Refuse a coexistence UID shared with another package")
    return own[0]


@dataclass
class TableState:
    family: str
    chain: str
    present: bool
    rules: list[str]
    owned_output_positions: list[int]
    foreign_references: list[str]
    output_without_owned: list[tuple[str, ...]]
    problems: list[str] = field(default_factory=list)

    @property
    def attached(self) -> bool:
        return bool(self.owned_output_positions)

    @property
    def compatible(self) -> bool:
        return not self.problems and not self.foreign_references

    def signature(self) -> tuple:
        return (self.present, tuple(tuple(shlex.split(line)) for line in self.rules),
                tuple(self.owned_output_positions), tuple(self.foreign_references))

    def record(self) -> dict:
        return {"family": self.family, "present": self.present, "attached": self.attached,
                "ownedJumpCount": len(self.owned_output_positions), "rules": self.rules,
                "expectedContents": not self.problems, "foreignReferences": self.foreign_references,
                "problems": self.problems}


def parse_table(family: str, output: str, chain: str, uid: int,
                cdn_ips: list[str] | tuple[str, ...] = ()) -> TableState:
    declarations = []
    rules = []
    owned_positions = []
    foreign = []
    other_output = []
    output_position = 0
    own_tokens = tuple(shlex.split("-A " + owned_jump(uid, chain)))
    for raw in output.splitlines():
        tokens = tuple(shlex.split(raw))
        if not tokens:
            continue
        if tokens[0] == "-P" and len(tokens) == 3:
            continue
        if tokens[0] == "-N" and len(tokens) == 2:
            declarations.append(tokens[1])
            continue
        if tokens[0] != "-A" or len(tokens) < 3:
            raise RuntimeError(f"Cannot safely parse the complete {family} filter table")
        if tokens[1] == chain:
            rules.append(raw)
        if tokens[1] == "OUTPUT":
            output_position += 1
            if tokens == own_tokens:
                owned_positions.append(output_position)
            else:
                other_output.append(tokens)
        references = any((value in ("-j", "-g", "--jump", "--goto") and
                          index + 1 < len(tokens) and tokens[index + 1] == chain) or
                         value in ("--jump=" + chain, "--goto=" + chain)
                         for index, value in enumerate(tokens))
        if references and tokens != own_tokens:
            foreign.append(raw)
    if len(declarations) != len(set(declarations)):
        raise RuntimeError(f"Duplicate chain declarations in {family} output")
    present = chain in declarations
    problems = []
    if present and not known_rule_set(family, chain, cdn_ips, rules):
        problems.append("Existing Seraph chain has unexpected contents")
    if not present and (rules or owned_positions or foreign):
        problems.append("References or rules exist without the expected chain declaration")
    return TableState(family, chain, present, rules, owned_positions, foreign, other_output, problems)


def require_owned(state: TableState) -> None:
    if not state.compatible:
        detail = "; ".join(state.problems) or "Unknown chain references"
        raise RuntimeError(f"Preserve {state.family} rules without mutation: {detail}")


def rule_tokens(lines: list[str]) -> list[tuple[str, ...]]:
    return [tuple(shlex.split(line)) for line in lines]


def dynamic_official_cdn_rule_set(family: str, chain: str, lines: list[str]) -> bool:
    """Recognize a previously installed CDN allowlist after DNS rotation.

    The owned chain is accepted only when its complete shape is still the
    narrow local-loopback policy followed by IPv4 TCP/443 returns and the
    terminal reject. This lets an online install replace stale Akamai
    addresses atomically while continuing to reject arbitrary rules.
    """
    if family != "iptables":
        return False
    actual = rule_tokens(lines)
    prefix = rule_tokens(expected_rules(family, chain))[:2]
    suffix = rule_tokens(expected_rules(family, chain))[-1:]
    if len(actual) < len(prefix) + len(suffix) or actual[:2] != prefix or actual[-1:] != suffix:
        return False
    seen = []
    for rule in actual[2:-1]:
        if len(rule) != 12 or rule[:3] != ("-A", chain, "-d") or \
                rule[4:] != ("-p", "tcp", "-m", "tcp", "--dport", "443", "-j", "RETURN"):
            return False
        target = rule[3]
        if re.fullmatch(r"(?:[0-9]{1,3}\.){3}0/24", target):
            prefix = target[:-3]
            try:
                if any(int(part) > 255 for part in prefix.split(".")):
                    return False
            except ValueError:
                return False
        elif re.fullmatch(r"(?:[0-9]{1,3}\.){3}[0-9]{1,3}/32", target):
            # Accept the old per-edge form only during migration when each
            # edge belongs to one of the currently observed official /24s.
            # This lets one atomic install replace stale /32 rules without
            # treating an unrelated pre-existing allowlist as ours.
            octets = target[:-3].split(".")
            try:
                if any(int(part) > 255 for part in octets):
                    return False
            except ValueError:
                return False
        else:
            return False
        if target in seen:
            return False
        seen.append(target)
    return True


def legacy_cdn_boundary_rule_set(family: str, chain: str, lines: list[str]) -> bool:
    """Recognize the pre-online-CDN chain so it can be relaxed in place.

    The old implementation had the same two loopback returns, optional
    Akamai /32 or /24 TCP/443 returns, and a terminal REJECT. The chain name
    is owned by this package; accepting only that complete shape lets install
    atomically remove the obsolete external restriction without touching a
    foreign chain.
    """
    if family == "ip6tables":
        return rule_tokens(lines) == [tuple(shlex.split(
            f"-A {chain} -j REJECT --reject-with icmp6-port-unreachable"))]
    if family != "iptables":
        return False
    actual = rule_tokens(lines)
    prefix = rule_tokens(expected_rules(family, chain))
    if len(actual) < len(prefix) + 1 or actual[:len(prefix)] != prefix:
        return False
    if actual[-1:] != [tuple(shlex.split(
            f"-A {chain} -j REJECT --reject-with icmp-port-unreachable"))]:
        return False
    for rule in actual[len(prefix):-1]:
        if len(rule) != 12 or rule[:3] != ("-A", chain, "-d") or \
                rule[4:] != ("-p", "tcp", "-m", "tcp", "--dport", "443", "-j", "RETURN"):
            return False
        target = rule[3]
        if re.fullmatch(r"(?:[0-9]{1,3}\.){3}(?:0/24|[0-9]{1,3}/32)", target):
            octets = target.split("/")[0].split(".")
            try:
                if any(int(part) > 255 for part in octets):
                    return False
            except ValueError:
                return False
        else:
            return False
    return True


def known_rule_set(family: str, chain: str, cdn_ips: list[str], lines: list[str]) -> bool:
    actual = rule_tokens(lines)
    if actual == rule_tokens(expected_rules(family, chain)):
        return True
    # Accept the former restricted shape only long enough for install to
    # replace it with the local-only chain. Status can still describe it while
    # an upgrade is pending.
    if legacy_cdn_boundary_rule_set(family, chain, lines):
        return True
    if family != "iptables" or not cdn_ips:
        return False
    networks = set(cdn_edge_networks(list(cdn_ips)))
    # The dynamic shape check is deliberately independent of the exact A
    # record set, but a legacy /32 must be inside a currently observed /24.
    if not dynamic_official_cdn_rule_set(family, chain, lines):
        return False
    for rule in actual[2:-1]:
        target = rule[3]
        if target.endswith("/32"):
            octets = target[:-3].split(".")
            target_network = ".".join(octets[:3]) + ".0/24"
        else:
            target_network = target
        if target_network not in networks:
            return False
    return True


class Device:
    """Injectable device boundary; synthetic tests never instantiate ADB commands."""

    def __init__(self, adb: Path, transport: int):
        self.adb = adb
        self.transport = transport

    def shell(self, command: str, *, root: bool = True) -> str:
        command = "su -c " + shlex.quote(command) if root else command
        result = subprocess.run([str(self.adb), "-t", str(self.transport), "shell", command],
                                capture_output=True, timeout=30)
        output = result.stdout.decode("utf-8", errors="replace").strip()
        error = result.stderr.decode("utf-8", errors="replace").strip()
        if result.returncode:
            raise RuntimeError(f"Device action failed ({result.returncode}): {error or output}")
        return output

    def package_uid(self) -> int:
        return package_uid(self.shell("pm list packages -U --user 0", root=False))

    def resolve_official_cdn_ipv4(self) -> list[str]:
        """Resolve the CDN using the same Android resolver as the app.

        Akamai commonly returns a different edge set to the host resolver.
        The UID firewall must therefore include the device's current A
        records; otherwise the Java pre-Unity connectivity probe can be
        rejected even while the host-side DNS result is valid.
        """
        hosts = " ".join(shlex.quote(host) for host in OFFICIAL_CDN_HOSTS)
        output = self.shell(
            "for host in " + hosts + "; do for i in 1 2 3 4; do "
            "/system/bin/ping -c 1 -W 2 \"$host\" 2>/dev/null || true; "
            "done; done", root=False)
        values = re.findall(
            r"\bPING\s+[^\s(]+\s+\(((?:[0-9]{1,3}\.){3}[0-9]{1,3})\)",
            output)
        return validate_cdn_ips(values)

    def table(self, family: str) -> str:
        if family not in FAMILIES:
            raise ValueError("Unsupported address family")
        # A nonzero result is an error, never evidence that a chain is absent.
        return self.shell(f"/system/bin/{family} -w 5 -S")

    def restore(self, family: str, commands: list[str]) -> None:
        if family not in FAMILIES:
            raise ValueError("Unsupported address family")
        body = "*filter\n" + "\n".join(commands) + "\nCOMMIT\n"
        # No ':' declaration for an existing chain: --noflush leaves other
        # chains intact. -X and all -D operations commit together or not at all.
        self.shell("set -eu; printf '%s' " + shlex.quote(body) +
                   f" | /system/bin/{family}-restore -w 5 --noflush")

    def ensure_stopped(self, uid: int) -> None:
        output = self.shell(
            "set -eu; for f in /proc/[0-9]*/status; do if test -r \"$f\"; then "
            "awk -v u=" + str(uid) + " '$1 == \"Uid:\" && ($2 == u || $3 == u || "
            "$4 == u || $5 == u) {print FILENAME, $2, $3, $4, $5}' \"$f\" || "
            "{ test ! -e \"$f\" || exit 1; }; fi; done")
        if output:
            raise RuntimeError("Stop all coexistence UID processes before changing its network boundary")


class BoundaryFailure(RuntimeError):
    def __init__(self, message: str, record: dict):
        super().__init__(message)
        self.record = record


@dataclass
class Change:
    before: TableState
    kind: str
    cdn_ips: tuple[str, ...] = ()
    committed: bool = False
    outcome_unknown: bool = False


class NetworkBoundary:
    def __init__(self, device: Device):
        self.device = device

    def state(self, family: str, chain: str, uid: int,
              cdn_ips: list[str] | tuple[str, ...] = ()) -> TableState:
        return parse_table(family, self.device.table(family), chain, uid, cdn_ips)

    def observations(self, chain: str, uid: int,
                     cdn_ips: list[str] | tuple[str, ...] = ()) -> list[dict]:
        result = []
        for family in FAMILIES:
            try:
                result.append(self.state(family, chain, uid, cdn_ips).record())
            except Exception as error:
                result.append({"family": family, "present": None, "attached": None,
                               "stateUnknown": True, "error": str(error)})
        return result

    def apply(self, family: str, commands: list[str], uid: int) -> None:
        self.device.ensure_stopped(uid)
        self.device.restore(family, commands)

    def rollback_addition(self, change: Change, chain: str, uid: int) -> None:
        before = change.before
        current = self.state(before.family, chain, uid, change.cdn_ips)
        require_owned(current)
        if not before.present:
            if not current.present:
                return
            if len(current.owned_output_positions) > 1:
                raise RuntimeError("Preserve a newly created chain with additional concurrent references")
            commands = ["-D " + owned_jump(uid, chain)] * len(current.owned_output_positions)
            commands += [line.replace("-A ", "-D ", 1) for line in current.rules]
            commands += ["-X " + chain]
        else:
            if not current.present:
                raise RuntimeError("Baseline chain disappeared; preserve unknown state")
            if len(current.owned_output_positions) == len(before.owned_output_positions):
                return
            if len(current.owned_output_positions) != len(before.owned_output_positions) + 1:
                raise RuntimeError("Owned jump count changed concurrently; preserve baseline protection")
            commands = ["-D " + owned_jump(uid, chain)]
        self.apply(before.family, commands, uid)
        actual = self.state(before.family, chain, uid, change.cdn_ips)
        if actual.present != before.present or len(actual.owned_output_positions) != len(before.owned_output_positions):
            raise RuntimeError("Addition rollback did not restore the baseline")
        require_owned(actual)

    def rollback_removal(self, change: Change, chain: str, uid: int) -> None:
        before = change.before
        current = self.state(before.family, chain, uid, change.cdn_ips)
        require_owned(current)
        if current.present:
            if current.signature() == before.signature():
                return
            raise RuntimeError("A chain appeared after removal; preserve the concurrent object")
        if current.output_without_owned != before.output_without_owned:
            raise RuntimeError("OUTPUT changed concurrently; preserve it without guessing insertion positions")
        commands = ["-N " + chain, *expected_rules(before.family, chain, change.cdn_ips)]
        for position in before.owned_output_positions:
            commands.append(f"-I OUTPUT {position}" + owned_jump(uid, chain)[len("OUTPUT"):])
        self.apply(before.family, commands, uid)
        if self.state(before.family, chain, uid, change.cdn_ips).signature() != before.signature():
            raise RuntimeError("Removal rollback did not restore the verified baseline")

    def rollback_update(self, change: Change, chain: str, uid: int) -> None:
        before = change.before
        current = self.state(before.family, chain, uid, change.cdn_ips)
        if not current.present or current.foreign_references:
            raise RuntimeError("Updated chain became unavailable or gained a foreign reference")
        commands = [line.replace("-A ", "-D ", 1) for line in current.rules]
        commands += [line.replace("-A ", "-A ", 1) for line in before.rules]
        self.apply(before.family, commands, uid)
        if self.state(before.family, chain, uid, change.cdn_ips).signature() != before.signature():
            raise RuntimeError("Update rollback did not restore the verified baseline")

    def rollback_attach(self, change: Change, chain: str, uid: int) -> None:
        before = change.before
        current = self.state(before.family, chain, uid, change.cdn_ips)
        require_owned(current)
        if not current.present or len(current.owned_output_positions) != len(before.owned_output_positions) + 1:
            raise RuntimeError("Attached chain lost its exact newly-added jump")
        commands = ["-D " + owned_jump(uid, chain)]
        self.apply(before.family, commands, uid)
        if self.state(before.family, chain, uid, change.cdn_ips).signature() != before.signature():
            raise RuntimeError("Attach rollback did not restore the verified baseline")

    def manage(self, action: str, *, profile_hash: str | None = None,
               prior_record: dict | None = None, reuse_only: bool = False,
               cdn_ips: list[str] | tuple[str, ...] = ()) -> dict:
        if action not in ("install", "status", "remove"):
            raise ValueError("Unsupported boundary action")
        if reuse_only and action != "install":
            raise ValueError("Reuse-only verification applies to install; status already reads only")
        cdn_ips = validate_cdn_ips(list(cdn_ips))
        record = {"schemaVersion": 3, "action": action, "package": PACKAGE,
                  "recordedAt": datetime.now(timezone.utc).isoformat(),
                  "profileSha256": profile_hash, "allowedIPv4": "127.0.0.1",
                  "allowedTcpPorts": list(PORTS), "allowedCdnIPv4": [],
                  "officialCdnHost": None, "officialCdnHosts": list(OFFICIAL_CDN_HOSTS),
                  "externalNetwork": "allowed", "ipv6Allowed": True,
                  "cloneUidSocketTestsPerformed": False, "complete": False,
                  "rollbackOnlyNewObjects": action == "install", "rollback": []}
        changes: list[Change] = []
        uid = None
        chain = None
        try:
            uid = self.device.package_uid()
            chain = "SERAPH_UID_" + str(uid)
            record.update({"uid": uid, "chain": chain})
            if self.device.shell("id -u") != "0":
                raise RuntimeError("Network rule management requires verified UID 0")
            record["bootId"] = self.device.shell("cat /proc/sys/kernel/random/boot_id", root=False)
            previous_uid = (prior_record or {}).get("uid")
            if previous_uid is not None and previous_uid != uid:
                record.update({"previousRecordedUid": previous_uid, "previousUidRulesPreserved": True})
            # Complete preflight for both families before any mutation.
            states = {}
            errors = []
            for family in FAMILIES:
                try:
                    states[family] = self.state(family, chain, uid, cdn_ips)
                except Exception as error:
                    errors.append(str(error))
            if errors:
                raise RuntimeError("; ".join(errors))
            if action == "status":
                record["families"] = [states[family].record() for family in FAMILIES]
                record["complete"] = True
                record["boundaryActive"] = all(state.compatible and state.present and state.attached
                                               for state in states.values())
                return record
            for family, state in states.items():
                if state.foreign_references:
                    raise RuntimeError("Foreign chain reference detected; preserve boundary")
                if state.present and not known_rule_set(family, chain, cdn_ips, state.rules):
                    raise RuntimeError("Existing Seraph chain has unexpected contents")
            if action == "install" and not re.fullmatch(r"[0-9a-f]{64}", profile_hash or ""):
                raise ValueError("An exact validated APK profile SHA256 is required")
            if reuse_only and not all(state.present and state.attached for state in states.values()):
                raise RuntimeError("Reuse-only verification requires both existing verified address-family boundaries")

            for family in FAMILIES:
                before = states[family]
                current_rules_match = before.present and rule_tokens(before.rules) == rule_tokens(expected_rules(family, chain, cdn_ips))
                if (action == "install" and before.present and before.attached and current_rules_match) or \
                        (action == "remove" and not before.present):
                    continue
                latest = self.state(family, chain, uid, cdn_ips)
                require_owned(latest)
                if latest.signature() != before.signature():
                    raise RuntimeError("Network boundary changed after preflight; preserve it")
                if action == "install":
                    if before.present and before.attached:
                        commands = [line.replace("-A ", "-D ", 1) for line in before.rules]
                        commands += expected_rules(family, chain, cdn_ips)
                        kind = "update"
                    elif before.present:
                        commands = [line.replace("-A ", "-D ", 1) for line in before.rules]
                        commands += expected_rules(family, chain, cdn_ips)
                        commands += ["-I " + owned_jump(uid, chain)]
                        kind = "attach"
                    else:
                        commands = ["-N " + chain, *expected_rules(family, chain, cdn_ips)]
                        kind = "add"
                    if kind == "add":
                        commands += ["-I " + owned_jump(uid, chain)]
                else:
                    commands = ["-D " + owned_jump(uid, chain)] * len(before.owned_output_positions)
                    commands += [line.replace("-A ", "-D ", 1) for line in before.rules]
                    commands += ["-X " + chain]
                    kind = "remove"
                # A failed process precheck has no transaction outcome to infer.
                self.device.ensure_stopped(uid)
                change = Change(before, kind, tuple(cdn_ips))
                changes.append(change)
                try:
                    self.device.restore(family, commands)
                    change.committed = True
                except Exception:
                    # An ADB transport failure may happen after commit. Without
                    # acknowledgement, record actual state but claim no ownership.
                    change.outcome_unknown = True
                    raise
                actual = self.state(family, chain, uid, cdn_ips)
                require_owned(actual)
                if action == "install":
                    if not actual.present or not actual.attached or \
                            (kind == "add" and len(actual.owned_output_positions) != len(before.owned_output_positions) + 1) or \
                            (kind == "attach" and len(actual.owned_output_positions) != len(before.owned_output_positions) + 1) or \
                            (kind == "update" and len(actual.owned_output_positions) != len(before.owned_output_positions)) or \
                            rule_tokens(actual.rules) != rule_tokens(expected_rules(family, chain, cdn_ips)):
                        raise RuntimeError("Installed boundary verification failed")
                elif actual.present or actual.attached:
                    raise RuntimeError("Removed boundary verification failed")
            record["families"] = self.observations(chain, uid, cdn_ips)
            if any(item.get("stateUnknown") for item in record["families"]):
                raise RuntimeError("Final network boundary observation failed")
            if action == "install" and not all(item["present"] and item["attached"] and
                                               item["expectedContents"] and not item["foreignReferences"]
                                               for item in record["families"]):
                raise RuntimeError("Both address families must have the verified per-UID boundary attached")
            if action == "remove" and any(item["present"] or item["attached"] for item in record["families"]):
                raise RuntimeError("Both owned address-family chains must be removed")
            record["complete"] = True
            record["reused"] = action == "install" and not changes
            record["boundaryActive"] = action == "install"
            return record
        except Exception as error:
            record["error"] = str(error)
            for change in reversed(changes):
                item = {"family": change.before.family, "kind": change.kind,
                        "confirmedCommit": change.committed, "outcomeUnknown": change.outcome_unknown}
                if change.outcome_unknown:
                    item["preserved"] = True
                    item["reason"] = "Transaction acknowledgement missing; no unproven object was removed"
                elif change.committed:
                    try:
                        if change.kind == "add":
                            self.rollback_addition(change, chain, uid)
                        elif change.kind == "attach":
                            self.rollback_attach(change, chain, uid)
                        elif change.kind == "update":
                            self.rollback_update(change, chain, uid)
                        else:
                            self.rollback_removal(change, chain, uid)
                        item["restoredBaseline"] = True
                    except Exception as rollback_error:
                        item["preserved"] = True
                        item["error"] = str(rollback_error)
                record["rollback"].append(item)
            if chain is not None and uid is not None:
                record["families"] = self.observations(chain, uid, cdn_ips)
            record["partial"] = True
            raise BoundaryFailure(str(error), record) from error


def profile_digest(apk: Path) -> tuple[str, bool]:
    with zipfile.ZipFile(apk) as archive:
        profile_bytes = archive.read("assets/seraph/profile.json")
    profile = json.loads(profile_bytes)
    if profile.get("package") != PACKAGE or \
            profile.get("apiBase") != "http://127.0.0.1:18443" or \
            profile.get("platformBase") != "http://127.0.0.1:18443" or \
            profile.get("clockEndpoint") != "http://127.0.0.1:18767/api/client/server-clock":
        raise ValueError("The boundary supports only the current explicit coexistence loopback profile")
    if type(profile.get("officialCdnEnabled", False)) is not bool:
        raise ValueError("officialCdnEnabled must be an exact Boolean")
    return hashlib.sha256(profile_bytes).hexdigest(), bool(profile.get("officialCdnEnabled", False))


def write_record(path: Path, record: dict) -> None:
    temporary = path.with_name(path.name + ".tmp-" + secrets.token_hex(6))
    temporary.write_bytes((json.dumps(record, indent=2) + "\n").encode("utf-8"))
    temporary.replace(path)


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("action", choices=("install", "status", "remove"))
    parser.add_argument("--adb", required=True, type=Path)
    parser.add_argument("--transport", required=True, type=int)
    parser.add_argument("--base-apk", type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--reuse-only", action="store_true",
                        help="For install, verify/reuse existing rules and refuse any device mutation")
    args = parser.parse_args()
    if args.transport < 1:
        raise ValueError("Use an actual positive transport ID")
    args.output.mkdir(parents=True, exist_ok=True)
    prior_path = args.output / "network-boundary-install.json"
    prior = json.loads(prior_path.read_text(encoding="utf-8")) if prior_path.exists() else None
    profile_hash = None
    official_cdn = False
    if args.action == "install":
        if args.base_apk is None:
            raise ValueError("Use the exact signed base APK for the boundary record")
        profile_hash, official_cdn = profile_digest(args.base_apk)
    device = Device(args.adb, args.transport)
    # The Windows clientpatch leaves Addressables/CDN requests to the normal
    # game HTTP stack. Do not resolve, probe, or turn CDN edges into firewall
    # rules here; DNS rotation and regional origins must remain transparent.
    cdn_ips = []
    target = args.output / ("network-boundary-" + args.action + ".json")
    boundary = NetworkBoundary(device)
    try:
        record = boundary.manage(args.action, profile_hash=profile_hash, prior_record=prior,
                                 reuse_only=args.reuse_only, cdn_ips=cdn_ips)
    except BoundaryFailure as error:
        write_record(target, error.record)
        print(json.dumps(error.record, indent=2))
        raise SystemExit(1) from error
    write_record(target, record)
    print(json.dumps({"action": args.action, "uid": record["uid"], "complete": record["complete"],
                      "reused": record.get("reused", False), "boundaryActive": record["boundaryActive"],
                      "families": record["families"], "cloneUidSocketTestsPending": True}, indent=2))


if __name__ == "__main__":
    main()
