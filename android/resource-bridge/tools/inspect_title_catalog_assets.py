"""Bounded title-asset evidence from a previously validated, pinned APK catalog graph.

This reuses its exact SHA-bound graph; it does not reparse the entire catalog or
assume that reverse parents are trusted. Public title-like keys are candidates.
"""
from __future__ import annotations

import argparse
from collections import deque
from dataclasses import replace
import hashlib
import json
import os
from pathlib import Path
import re
import sys

sys.dont_write_bytecode = True
import inspect_addressables_catalog as c

MAX_PARENTS = 64
MAX_SEEDS = 8
MAX_PUBLIC_KEYS = 16
ORIGINAL_PACKAGE = re.compile(r"(?<![A-Za-z0-9_.])com\.heavenburnsred(?![A-Za-z0-9_.])")


def read_location_metadata(reader: c.Reader, node: c.Location) -> c.Location:
    primary, internal, provider, dep_id, _unused, extra, type_id = reader.value(node.offset, "<IIIIiII")
    deps = tuple(target for (target,) in reader.array(dep_id, "<I"))
    c.require(deps == node.dependency_offsets and dep_id == node.dependency_set_offset,
              "reused-graph-dependency-mismatch")
    resource_type = reader.declared_type(type_id)[1]
    provider_name = reader.string(provider, ".")
    typed = reader.typed_object(extra)
    extra_type = typed[0][1] if typed else None
    c.require(resource_type == node.resource_type and provider_name == node.provider and
              extra_type == node.extra_type, "reused-graph-location-type-mismatch")
    return replace(node, primary_key=reader.string(primary, "/"),
                   internal_id=reader.string(internal, "/"))


def graph_from_json(graph: dict, reader: c.Reader, limits: c.Limits) -> dict[int, c.Location]:
    c.require(isinstance(graph, dict) and isinstance(graph.get("locations"), list) and
              isinstance(graph.get("dependencySets"), list), "reused-graph-schema-invalid")
    rows = graph["locations"]
    c.require(0 < len(rows) <= limits.locations, "reused-location-count-invalid")
    sets, item_count = {}, 0
    for entry in graph["dependencySets"]:
        c.require(isinstance(entry, dict) and type(entry.get("offset")) is int and
                  isinstance(entry.get("targets"), list), "reused-dependency-set-schema-invalid")
        offset, targets = entry["offset"], entry["targets"]
        c.require(offset not in sets and len(targets) <= limits.array_items, "reused-dependency-set-invalid")
        c.require(all(type(target) is int and 0 <= target <= c.OFFSET_MASK for target in targets),
                  "reused-dependency-offset-invalid")
        actual = tuple(target for (target,) in reader.array(offset, "<I"))
        c.require(actual == tuple(targets) and len(set(actual)) == len(actual), "reused-dependency-set-mismatch")
        item_count += len(actual)
        c.require(item_count <= limits.total_array_items, "reused-dependency-item-limit")
        sets[offset] = actual
    result, edges = {}, 0
    for row in rows:
        c.require(isinstance(row, dict) and type(row.get("offset")) is int and
                  type(row.get("dependencySetOffset")) is int and isinstance(row.get("resourceType"), str) and
                  (row.get("provider") is None or isinstance(row.get("provider"), str)) and
                  (row.get("extraType") is None or isinstance(row.get("extraType"), str)), "reused-location-schema-invalid")
        offset, dependency_set = row["offset"], row["dependencySetOffset"]
        c.require(offset not in result and dependency_set in sets, "reused-location-offset-invalid")
        reader.span(offset, 28)
        edges += len(sets[dependency_set])
        c.require(edges <= limits.dependency_edges, "reused-graph-edge-limit")
        result[offset] = c.Location(offset, None, None, row["provider"], row["resourceType"],
            dependency_set, sets[dependency_set], row["extraType"], None, None, None)
    c.validate_graph(result, limits)
    return result


def public_key(value: str | None) -> bool:
    return (isinstance(value, str) and 0 < len(value) <= 1024 and value.isprintable() and
            "\0" not in value and not value.startswith(("http:", "https:")))


def title_asset_evidence(reader: c.Reader, locations: dict[int, c.Location], known: dict,
                         inventory: dict, limits: c.Limits, pack_inventory: dict | None = None) -> dict:
    # Re-read fixed type/location/string fields only for bundle locations, not
    # provider initialization records or arbitrary resource payloads.
    recognized = {}
    public_path_counts = {"originalPackageLiteral": 0, "streamingAssetsMarker": 0,
                          "addressablesRuntimePathMarker": 0, "assetpackMarker": 0}
    runtime_templates = set()
    for offset, node in list(locations.items()):
        # Exact field decoding, rather than raw string/hex scanning, supplies
        # public path classification across the already validated location set.
        actual = read_location_metadata(reader, node)
        locations[offset] = actual
        internal_id = actual.internal_id or ""
        public_path_counts["originalPackageLiteral"] += ORIGINAL_PACKAGE.search(internal_id) is not None
        public_path_counts["streamingAssetsMarker"] += "StreamingAssets" in internal_id or "streamingAssetsPath" in internal_id
        public_path_counts["addressablesRuntimePathMarker"] += "Addressables.RuntimePath" in internal_id
        public_path_counts["assetpackMarker"] += "assetpack" in internal_id.casefold()
        if "RuntimePath" in internal_id or "streamingAssetsPath" in internal_id:
            runtime_templates.add(re.sub(r"[0-9a-f]{32}\.bundle", "<public-bundle-id>.bundle", internal_id))
        if node.resource_type == c.BUNDLE_TYPE:
            identity = c.canonical_bundle(actual, inventory["gameVersion"])
            if identity:
                recognized[offset] = identity
    coverage, _unused_candidates = c.analyze_coverage(locations, known, inventory, limits)
    c.require(coverage["allKnownCoverageReliable"], "known-coverage-not-reliable-for-title-assessment")
    titles = [entry for entry in known["entries"] if entry.get("role") == "existing-title"]
    c.require(len(titles) == 1, "existing-title-seed-not-unique")
    title = titles[0]
    title_offsets = [offset for offset, identity in recognized.items()
                     if identity == ("remote-public-bundle", title["version"])]
    c.require(len(title_offsets) == 1, "title-bundle-location-not-unique")
    title_offset = title_offsets[0]
    parent_ids = {offset for offset, node in locations.items() if node.resource_type != c.BUNDLE_TYPE and
                  title_offset in node.dependency_offsets}
    # PrimaryKey plus exact key-table associations are evidence. Naming is used
    # only to rank candidate asset seeds, never to approve any resource or parent.
    parent_metadata = {}
    for offset in parent_ids:
        node = read_location_metadata(reader, locations[offset])
        locations[offset] = node
        parent_metadata[offset] = {"primaryKey": node.primary_key if public_key(node.primary_key) else None,
            "keyAliases": set(), "allStringKeyCount": 0, "titleKeyMatched": False}
    header = reader.value(0, "<8I")
    for key_id, set_id in reader.array(header[2], "<II", limits.keys):
        matched = [offset for (offset,) in reader.array(set_id, "<I") if offset in parent_ids]
        if not matched:
            continue
        kind, key = reader.key(key_id)
        if kind == "System.String" and public_key(key):
            for offset in matched:
                row = parent_metadata[offset]
                row["allStringKeyCount"] += 1
                if "title" in key.casefold():
                    row["titleKeyMatched"] = True
                if len(row["keyAliases"]) < MAX_PUBLIC_KEYS:
                    row["keyAliases"].add(key)
                elif "title" in key.casefold():
                    non_title = next((value for value in row["keyAliases"] if "title" not in value.casefold()), None)
                    if non_title is not None:
                        row["keyAliases"].remove(non_title)
                        row["keyAliases"].add(key)
    def names(offset):
        metadata = parent_metadata[offset]
        return ([metadata["primaryKey"]] if metadata["primaryKey"] else []) + list(metadata["keyAliases"])
    def title_named(offset):
        return parent_metadata[offset]["titleKeyMatched"] or any("title" in name.casefold() for name in names(offset))
    ordering = sorted(parent_ids, key=lambda offset: (not title_named(offset),
        locations[offset].resource_type != "UnityEngine.GameObject", parent_metadata[offset]["primaryKey"] or "", offset))
    selected = ordering[:MAX_PARENTS]
    title_named_all = [offset for offset in ordering if title_named(offset)]
    parents = []
    for offset in selected:
        node, metadata = locations[offset], parent_metadata[offset]
        parents.append({"locationOffset": offset, "primaryKey": metadata["primaryKey"],
            "publicInternalId": node.internal_id if public_key(node.internal_id) else None,
            "publicKeyAliases": sorted(metadata["keyAliases"]),
            "totalPublicStringKeys": metadata["allStringKeyCount"],
            "publicKeysTruncated": metadata["allStringKeyCount"] > len(metadata["keyAliases"]),
            "resourceType": node.resource_type, "provider": node.provider,
            "directDependencySetOffset": node.dependency_set_offset,
            "directDependencyCount": len(node.dependency_offsets),
            "exactTitleBundleDependencyOffset": title_offset,
            "titleNameRelatedCandidate": title_named(offset), "approvedAssetSeed": False})
    by_version = {}
    for item in inventory["entries"]:
        by_version.setdefault(item["version"], []).append(item)
    packaged_by_id = {}
    if pack_inventory is not None:
        c.require(isinstance(pack_inventory, dict) and isinstance(pack_inventory.get("entries"), list),
                  "pack-inventory-schema-invalid")
        for item in pack_inventory["entries"]:
            c.require(isinstance(item, dict) and isinstance(item.get("name"), str) and type(item.get("size")) is int,
                      "pack-inventory-entry-schema-invalid")
            match = re.fullmatch(r"assets/assetpack/aa/Android/([0-9a-f]{32})\.bundle", item["name"])
            if match:
                packaged_by_id.setdefault(match[1], []).append(item)
    known_versions = {entry["version"] for entry in known["entries"]}
    subgraphs = []
    for seed in title_named_all[:MAX_SEEDS]:
        visited, queued = set(), {seed}
        queue = deque([seed])
        while queue:
            offset = queue.popleft()
            visited.add(offset)
            c.require(len(visited) <= limits.locations, "title-subgraph-node-limit")
            for target in locations[offset].dependency_offsets:
                if target not in queued:
                    queued.add(target)
                    queue.append(target)
        bundle_offsets = [offset for offset in visited if locations[offset].resource_type == c.BUNDLE_TYPE]
        remote_versions = {recognized[offset][1] for offset in bundle_offsets
                           if recognized.get(offset, (None, None))[0] == "remote-public-bundle"}
        mappings, missing, ambiguous, unsupported, bundle_paths = [], [], [], [], []
        for offset in sorted(bundle_offsets):
            identity = recognized.get(offset)
            if not identity:
                unsupported.append(offset)
                continue
            kind, version = identity
            node = locations[offset]
            packaged = packaged_by_id.get(version, [])
            bundle_paths.append({"locationOffset": offset, "publicBundleId": version,
                "publicInternalId": node.internal_id, "provider": node.provider, "resourceType": node.resource_type,
                "declaredPathKind": kind, "addressablesRuntimePathUsedByThisInternalId": "RuntimePath" in (node.internal_id or ""),
                "originalPackageLiteralInThisInternalId": ORIGINAL_PACKAGE.search(node.internal_id or "") is not None,
                "packagedInventoryMatches": len(packaged),
                "packagedMemberMetadata": packaged[0] if len(packaged) == 1 else None,
                "apkMemberPresenceDoesNotProveRuntimeResolution": True})
            if kind == "apk-local-bundle":
                continue
            matched = by_version.get(version, [])
            if len(matched) == 1:
                entry = matched[0]
                mappings.append({"locationOffset": offset, "cacheKey": entry["cacheKey"], "version": version,
                    "relativePath": entry["relativePath"], "expectedSize": entry["size"], "expectedMtimeUnix": entry["mtimeUnix"],
                    "alreadyInKnown51": version in known_versions, "freshRootSourceObservationRequired": version not in known_versions,
                    "approvedForProfile": False})
            elif not matched:
                missing.append(version)
            else:
                ambiguous.append({"version": version, "matches": len(matched)})
        subgraphs.append({"candidateAssetSeedOffset": seed, "publicKeys": names(seed),
            "publicAssetInternalId": locations[seed].internal_id if public_key(locations[seed].internal_id) else None,
            "assetResourceType": locations[seed].resource_type, "assetProvider": locations[seed].provider,
            "nameBasedSeedIsNotApproved": True, "reachableLocations": len(visited),
            "remoteBundleCount": len(remote_versions), "known51BundleCountInThisSubgraph": len(remote_versions & known_versions),
            "known51VersionsOutsideThisSubgraph": sorted(known_versions - remote_versions),
            "additionalRemoteVersions": sorted(remote_versions - known_versions),
            "isExactlyKnown51RemoteBundleSet": remote_versions == known_versions,
            "mappedBundles": mappings[:64], "mappedBundleCount": len(mappings), "mappedBundlesTruncated": len(mappings) > 64,
            "missingInventory": missing, "ambiguousInventory": ambiguous, "unsupportedBundleOffsets": unsupported,
            "bundlePublicPathsAndPackagedPresence": bundle_paths[:64], "bundlePathRowsTruncated": len(bundle_paths) > 64,
            "dependencyEdges": [{"fromLocationOffset": offset, "toLocationOffsets": list(locations[offset].dependency_offsets)}
                                for offset in sorted(visited)],
            "scope": "dependency closure of this candidate asset in the pinned APK catalog only",
            "runtimeTitleAssetIdentityVerified": False, "fullRuntimeDependencyClosureProven": False})
    return {"knownCoverage": coverage, "titleBundleVersion": title["version"], "titleBundleLocationOffset": title_offset,
        "titleBundleForwardDependencyCount": len(locations[title_offset].dependency_offsets),
        "directAssetParentCount": len(parent_ids), "emittedParentCount": len(parents),
        "parentsTruncated": len(parent_ids) > MAX_PARENTS, "titleNameRelatedParentCount": len(title_named_all),
        "parents": parents, "candidateAssetDependencySubgraphs": subgraphs,
        "candidateSubgraphsTruncated": len(title_named_all) > MAX_SEEDS,
        "parentsAreCandidatesNotTrustedSeeds": True, "profileChanged": False,
        "resourcesApproved": False, "freshNewSourceValidationPerformed": False,
        "publicLocationPathCounts": public_path_counts,
        "publicRuntimePathTemplates": sorted(runtime_templates),
        "evaluatedCandidateSubgraphEqualsKnown51": any(row["isExactlyKnown51RemoteBundleSet"] for row in subgraphs),
        "allKnown51AreTitleAssetClosureProven": False,
        "thatEqualityWouldRemainStaticCandidateEvidenceOnly": True,
        "fullRuntimeDependencyClosureProven": False, "connectionFailureCauseDetermined": False}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ["catalog", "graph", "assessment", "known", "inventory"]:
        parser.add_argument(f"--{name}", type=Path, required=True)
        parser.add_argument(f"--expect-{name}-sha256", required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--pack-inventory", type=Path)
    parser.add_argument("--expect-pack-inventory-sha256")
    parser.add_argument("--settings", type=Path)
    parser.add_argument("--expect-settings-sha256")
    args = parser.parse_args()
    c.require(args.output.is_absolute() and not args.output.exists(), "output-must-be-new-absolute-directory")
    c.require(os.name != "nt" or args.output.drive.lower() == "e:", "windows-output-must-use-e-drive")
    args.output.mkdir(parents=True)
    limits, inputs = c.Limits(), {}
    report = {"toolVersion": "0.1.0", "sourceReadOnly": True, "reusedPinnedGraph": True,
              "deviceAccessed": False, "networkUsed": False, "providersInitialized": False,
              "brokerPermissionsChanged": False, "profileChanged": False, "resourcesApproved": False}
    try:
        payloads = {}
        for name in ["catalog", "graph", "assessment", "known", "inventory"]:
            digest = getattr(args, f"expect_{name}_sha256")
            c.require(c.HEX64.fullmatch(digest) is not None, "expected-sha256-invalid")
            maximum = limits.catalog_bytes if name == "catalog" else (128 * 1024 * 1024 if name == "graph" else limits.json_bytes)
            data, identity = c.stable_bytes(getattr(args, name), maximum, digest)
            payloads[name], inputs[name] = data, identity
        report["inputs"] = inputs
        previous = json.loads(payloads["assessment"])
        c.require(previous["status"] == "parsed-known-coverage-reliable" and
                  previous["coverage"]["allKnownCoverageReliable"] is True, "reused-assessment-not-accepted")
        original_members = previous["inputs"]["metadata"]["members"]
        c.require(any(member["member"] == c.MEMBERS["catalog.bin"] and member["sha256"] == inputs["catalog"]["sha256"]
                      for member in original_members), "reused-assessment-catalog-identity-mismatch")
        c.require(previous["inputs"]["known"]["sha256"] == inputs["known"]["sha256"] and
                  previous["inputs"]["inventory"]["sha256"] == inputs["inventory"]["sha256"],
                  "reused-assessment-metadata-identity-mismatch")
        pack_inventory = None
        if args.pack_inventory is not None:
            c.require(c.HEX64.fullmatch(args.expect_pack_inventory_sha256 or "") is not None,
                      "pack-inventory-expected-sha256-invalid")
            pack_data, pack_identity = c.stable_bytes(args.pack_inventory, limits.json_bytes, args.expect_pack_inventory_sha256)
            pack_inventory = json.loads(pack_data)
            c.require(isinstance(pack_inventory, dict) and pack_inventory.get("apk_sha256") == previous["inputs"]["metadata"]["apkSha256"],
                      "pack-inventory-apk-identity-mismatch")
            inputs["packInventory"] = pack_identity
        if args.settings is not None:
            c.require(c.HEX64.fullmatch(args.expect_settings_sha256 or "") is not None, "settings-expected-sha256-invalid")
            settings_data, settings_identity = c.stable_bytes(args.settings, 64 * 1024, args.expect_settings_sha256)
            c.require(any(member["member"] == c.MEMBERS["settings.json"] and member["sha256"] == settings_identity["sha256"]
                          for member in original_members), "reused-settings-identity-mismatch")
            settings = json.loads(settings_data)
            c.require(settings.get("m_AddressablesVersion") == "2.9.1" and isinstance(settings.get("m_CatalogLocations"), list),
                      "public-settings-schema-invalid")
            catalog_locations = []
            for location in settings["m_CatalogLocations"]:
                c.require(isinstance(location, dict) and isinstance(location.get("m_InternalId"), str) and
                          isinstance(location.get("m_Provider"), str), "public-catalog-location-schema-invalid")
                catalog_locations.append({"publicInternalId": location["m_InternalId"], "provider": location["m_Provider"],
                    "originalPackageLiteral": ORIGINAL_PACKAGE.search(location["m_InternalId"]) is not None})
            report["publicSettingsPathEvidence"] = {"catalogLocations": catalog_locations,
                "declaredAddressablesVersion": "2.9.1", "providersInitialized": False,
                "runtimePathResolved": False, "playAssetPackManagerRequirementDetermined": False}
            inputs["settings"] = settings_identity
        reader = c.Reader(payloads["catalog"], limits)
        magic, version = reader.value(0, "<II")
        c.require(magic == c.ANDROID_MAGIC and version == 2, "reused-catalog-header-mismatch")
        locations = graph_from_json(json.loads(payloads["graph"]), reader, limits)
        c.require(len(locations) == previous["formatEvidence"]["locationCount"], "reused-location-count-mismatch")
        result = title_asset_evidence(reader, locations, json.loads(payloads["known"]), json.loads(payloads["inventory"]), limits, pack_inventory)
        report.update(status="title-asset-candidates-assessed", result=result)
        c.write_json(args.output / "title-asset-candidates.json", report)
        print(json.dumps({"status": report["status"], "directAssetParentCount": result["directAssetParentCount"],
            "titleNameRelatedParentCount": result["titleNameRelatedParentCount"],
            "subgraphs": [{"publicKeys": row["publicKeys"], "remoteBundleCount": row["remoteBundleCount"],
                "known51BundleCountInThisSubgraph": row["known51BundleCountInThisSubgraph"],
                "additionalRemoteCount": len(row["additionalRemoteVersions"])} for row in result["candidateAssetDependencySubgraphs"]]}, indent=2))
        return 0
    except (c.CatalogError, ValueError, KeyError, TypeError, AttributeError, IndexError, OverflowError, OSError) as error:
        report.update(status="rejected", errorCode=str(error) if isinstance(error, c.CatalogError) else type(error).__name__)
        c.write_json(args.output / "title-asset-candidates.json", report)
        print(json.dumps({"status": report["status"], "errorCode": report["errorCode"]}))
        return 2


if __name__ == "__main__":
    sys.dont_write_bytecode = True
    sys.exit(main())
