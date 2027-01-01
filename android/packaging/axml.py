"""Minimal lossless Android binary-XML editor for verified coexistence manifests.

Only manifest strings and explicitly selected nodes/attributes are changed. Resource
tables, Java class namespaces and all non-manifest game assets stay untouched.
"""
from __future__ import annotations

import struct
from dataclasses import dataclass

NONE = 0xFFFFFFFF
ANDROID_URI = "http://schemas.android.com/apk/res/android"
STRING = 3
BOOLEAN = 0x12
SDK_METADATA = "skip_decryption"
NOTIFICATION_ACTIVITY_METADATA = "custom_notification_android_activity"
CLONE_LAUNCHER_ACTIVITY = "org.seraph.offline.SeraphActivity"


def utf8_length(value: int) -> bytes:
    if value > 0x7FFF:
        raise ValueError("AXML UTF-8 string exceeds supported length")
    return bytes((0x80 | value >> 8, value & 0xFF)) if value > 0x7F else bytes((value,))


def utf16_length(value: int) -> bytes:
    return struct.pack("<HH", 0x8000 | value >> 16, value & 0xFFFF) if value > 0x7FFF else struct.pack("<H", value)


def read_length(data: bytes, offset: int, utf8: bool) -> tuple[int, int]:
    width = 1 if utf8 else 2
    first = int.from_bytes(data[offset:offset + width], "little")
    high = 0x80 if utf8 else 0x8000
    if first & high:
        second = int.from_bytes(data[offset + width:offset + width * 2], "little")
        return ((first & ~high) << (8 if utf8 else 16)) | second, offset + width * 2
    return first, offset + width


@dataclass
class Attribute:
    namespace: int
    name: int
    raw_value: int
    data_type: int
    data: int

    @classmethod
    def parse(cls, value: bytes) -> "Attribute":
        ns, name, raw, size, unused, kind, data = struct.unpack("<IIIHBBI", value)
        if size != 8 or unused != 0:
            raise ValueError("Unsupported Android typed value")
        return cls(ns, name, raw, kind, data)

    def encode(self) -> bytes:
        return struct.pack("<IIIHBBI", self.namespace, self.name, self.raw_value, 8, 0, self.data_type, self.data)


@dataclass
class Chunk:
    kind: int
    data: bytes


class Manifest:
    def __init__(self, data: bytes):
        if len(data) < 8 or struct.unpack_from("<HHI", data) != (3, 8, len(data)):
            raise ValueError("Invalid binary XML envelope")
        self.chunks: list[Chunk] = []
        self.strings: list[str] = []
        self.resource_ids: list[int] = []
        self.style_offsets: list[int] = []
        self.styles = b""
        offset = 8
        while offset < len(data):
            kind, header, size = struct.unpack_from("<HHI", data, offset)
            if header < 8 or size < header or offset + size > len(data):
                raise ValueError("Invalid binary XML chunk")
            value = data[offset:offset + size]
            if kind == 1:
                self._parse_strings(value)
            elif kind == 0x180:
                if header != 8 or (size - 8) % 4:
                    raise ValueError("Invalid XML resource map")
                self.resource_ids = list(struct.unpack_from(f"<{(size - 8) // 4}I", value, 8))
            self.chunks.append(Chunk(kind, value))
            offset += size
        if not self.strings or sum(chunk.kind == 1 for chunk in self.chunks) != 1:
            raise ValueError("Manifest requires exactly one string pool")

    def _parse_strings(self, data: bytes) -> None:
        kind, header, size, count, style_count, flags, start, styles_start = struct.unpack_from("<HHIIIIII", data)
        if header != 28:
            raise ValueError("Unsupported string pool header")
        self.flags = flags & ~1  # Appended/modified values are not sorted.
        offsets = struct.unpack_from(f"<{count}I", data, 28)
        self.style_offsets = list(struct.unpack_from(f"<{style_count}I", data, 28 + count * 4))
        self.styles = data[styles_start:] if styles_start else b""
        is_utf8 = bool(flags & 0x100)
        for entry in offsets:
            length, position = read_length(data, start + entry, is_utf8)
            if is_utf8:
                byte_length, position = read_length(data, position, True)
                value = data[position:position + byte_length].decode("utf-8")
            else:
                value = data[position:position + length * 2].decode("utf-16-le")
            self.strings.append(value)

    def intern(self, value: str) -> int:
        try:
            return self.strings.index(value)
        except ValueError:
            self.strings.append(value)
            return len(self.strings) - 1

    def _strings_chunk(self) -> bytes:
        offsets, encoded = [], bytearray()
        for value in self.strings:
            offsets.append(len(encoded))
            utf16 = value.encode("utf-16-le")
            if self.flags & 0x100:
                utf8 = value.encode("utf-8")
                encoded.extend(utf8_length(len(utf16) // 2) + utf8_length(len(utf8)) + utf8 + b"\0")
            else:
                encoded.extend(utf16_length(len(utf16) // 2) + utf16 + b"\0\0")
        encoded.extend(b"\0" * (-len(encoded) % 4))
        start = 28 + 4 * (len(offsets) + len(self.style_offsets))
        styles_start = start + len(encoded) if self.styles else 0
        body = (struct.pack(f"<{len(offsets)}I", *offsets) +
                struct.pack(f"<{len(self.style_offsets)}I", *self.style_offsets) + encoded + self.styles)
        return struct.pack("<HHIIIIII", 1, 28, 28 + len(body), len(offsets), len(self.style_offsets),
                           self.flags, start, styles_start) + body

    def start(self, chunk: Chunk) -> tuple[int, int, list[Attribute], tuple[int, int, int]]:
        if chunk.kind != 0x102:
            raise ValueError("Not an element start")
        ns, name, start, width, count, index_id, index_class, index_style = struct.unpack_from("<IIHHHHHH", chunk.data, 16)
        if start != 20 or width != 20 or len(chunk.data) != 16 + start + width * count:
            raise ValueError("Unsupported element attribute layout")
        attrs = [Attribute.parse(chunk.data[36 + i * 20:56 + i * 20]) for i in range(count)]
        return ns, name, attrs, (index_id, index_class, index_style)

    def _set_start(self, chunk: Chunk, ns: int, name: int, attrs: list[Attribute], indices: tuple[int, int, int]) -> None:
        # Android's styleable lookup merges attributes by increasing resource ID.
        # Appending an attribute with a smaller ID makes the framework skip it.
        # Keep the one-based id/class/style references attached to their attributes.
        if any(index < 0 or index > len(attrs) for index in indices):
            raise ValueError("Invalid element special-attribute index")
        ordered = sorted(enumerate(attrs), key=lambda item:
                         self.resource_ids[item[1].name] if item[1].name < len(self.resource_ids) else 0)
        positions = {original + 1: position + 1 for position, (original, _) in enumerate(ordered)}
        indices = tuple(positions[index] if index else 0 for index in indices)
        attrs = [attribute for _, attribute in ordered]
        payload = struct.pack("<IIHHHHHH", ns, name, 20, 20, len(attrs), *indices)
        payload += b"".join(attr.encode() for attr in attrs)
        chunk.data = struct.pack("<HHI", chunk.kind, 16, 16 + len(payload)) + chunk.data[8:16] + payload

    def text(self, attr: Attribute) -> str | None:
        return self.strings[attr.data] if attr.data_type == STRING else None

    def set_attribute(self, chunk: Chunk, name: str, value: str | bool, *, namespace: str = ANDROID_URI,
                      resource_id: int | None = None) -> None:
        ns, tag, attrs, indices = self.start(chunk)
        namespace_index, name_index = self.intern(namespace), self.intern(name)
        if resource_id is not None:
            self.resource_ids.extend([0] * max(0, name_index + 1 - len(self.resource_ids)))
            existing = self.resource_ids[name_index]
            if existing not in (0, resource_id):
                raise ValueError("Conflicting Android attribute resource ID")
            self.resource_ids[name_index] = resource_id
        match = next((attr for attr in attrs if attr.namespace == namespace_index and attr.name == name_index), None)
        if isinstance(value, bool):
            replacement = Attribute(namespace_index, name_index, NONE, BOOLEAN, NONE if value else 0)
        else:
            string_index = self.intern(value)
            replacement = Attribute(namespace_index, name_index, string_index, STRING, string_index)
        if match is not None:
            attrs[attrs.index(match)] = replacement
        else:
            attrs.append(replacement)
        self._set_start(chunk, ns, tag, attrs, indices)

    def add_query(self, original_package: str) -> None:
        for index, chunk in enumerate(self.chunks):
            if chunk.kind == 0x103 and self.strings[struct.unpack_from("<I", chunk.data, 20)[0]] == "queries":
                tag = self.intern("package")
                name = self.intern("name")
                value = self.intern(original_package)
                attr = Attribute(self.intern(ANDROID_URI), name, value, STRING, value)
                start = Chunk(0x102, struct.pack("<HHIII", 0x102, 16, 56, 0, NONE) +
                              struct.pack("<IIHHHHHH", NONE, tag, 20, 20, 1, 0, 0, 0) + attr.encode())
                end = Chunk(0x103, struct.pack("<HHIII", 0x103, 16, 24, 0, NONE) + struct.pack("<II", NONE, tag))
                self.chunks[index:index] = [start, end]
                return
        raise ValueError("Expected queries element is missing")

    def add_game_activity(self) -> None:
        """Keep a normal launcher for safe error UI and an internal Unity activity."""
        for index, chunk in enumerate(self.chunks):
            if chunk.kind != 0x102:
                continue
            _, tag, attrs, _ = self.start(chunk)
            if self.strings[tag] != "activity" or not any(
                    self.strings[attr.name] == "name" and self.text(attr) == "org.seraph.offline.SeraphActivity"
                    for attr in attrs):
                continue
            game_start = Chunk(chunk.kind, chunk.data)
            self.set_attribute(game_start, "name", "org.seraph.offline.SeraphGameActivity", resource_id=0x01010003)
            self.set_attribute(game_start, "exported", False, resource_id=0x01010010)
            game = [game_start]
            skip = 0
            for end_index in range(index + 1, len(self.chunks)):
                child = self.chunks[end_index]
                if child.kind == 0x102:
                    _, child_tag, _, _ = self.start(child)
                    if skip or self.strings[child_tag] == "intent-filter":
                        skip += 1
                        continue
                elif child.kind == 0x103:
                    if skip:
                        skip -= 1
                        continue
                    child_tag = self.strings[struct.unpack_from("<I", child.data, 20)[0]]
                    if child_tag == "activity":
                        game.append(Chunk(child.kind, child.data))
                        self.chunks[end_index + 1:end_index + 1] = game
                        return
                if not skip:
                    game.append(Chunk(child.kind, child.data))
            raise ValueError("Unity activity end element is missing")
        raise ValueError("Coexistence launcher is missing")

    def notification_open_activity(self) -> str | None:
        """Require notifications to reopen the launcher and its pre-Unity gates."""
        stack, found = [], []
        for index, chunk in enumerate(self.chunks):
            if chunk.kind == 0x102:
                namespace, tag, attrs, _ = self.start(chunk)
                tag_name = self.strings[tag]
                names = [attr for attr in attrs if self.strings[attr.name] == "name"]
                if tag_name == "meta-data" and any(self.text(attr) == NOTIFICATION_ACTIVITY_METADATA for attr in names):
                    values = [attr for attr in attrs if self.strings[attr.name] == "value"]
                    if (namespace != NONE or tuple(stack) != ("manifest", "application") or
                            len(attrs) != 2 or len(names) != 1 or len(values) != 1):
                        raise ValueError("Notification activity metadata must be one application child")
                    if (index + 1 >= len(self.chunks) or self.chunks[index + 1].kind != 0x103 or
                            struct.unpack_from("<II", self.chunks[index + 1].data, 16) != (NONE, tag)):
                        raise ValueError("Notification activity metadata must be an exact leaf element")
                    for attr, expected_id in ((names[0], 0x01010003), (values[0], 0x01010024)):
                        if (attr.namespace == NONE or self.strings[attr.namespace] != ANDROID_URI or
                                attr.data_type != STRING or attr.raw_value != attr.data or
                                attr.name >= len(self.resource_ids) or self.resource_ids[attr.name] != expected_id):
                            raise ValueError("Notification activity metadata must contain exact Android Strings")
                    value = self.text(values[0])
                    if value != CLONE_LAUNCHER_ACTIVITY:
                        raise ValueError("Notifications must enter the Seraph launcher before Unity")
                    found.append(value)
                stack.append(tag_name)
            elif chunk.kind == 0x103:
                tag_name = self.strings[struct.unpack_from("<I", chunk.data, 20)[0]]
                if not stack or stack.pop() != tag_name:
                    raise ValueError("Manifest element nesting is unbalanced")
        if stack or len(found) > 1:
            raise ValueError("Notification activity metadata is duplicated or manifest nesting is unbalanced")
        return found[0] if found else None

    def _application_end_index(self) -> int:
        stack, application_ends = [], []
        for index, chunk in enumerate(self.chunks):
            if chunk.kind == 0x102:
                _, tag, _, _ = self.start(chunk)
                stack.append(self.strings[tag])
            elif chunk.kind == 0x103:
                tag_name = self.strings[struct.unpack_from("<I", chunk.data, 20)[0]]
                if tuple(stack) == ("manifest", "application") and tag_name == "application":
                    application_ends.append(index)
                if not stack or stack.pop() != tag_name:
                    raise ValueError("Manifest element nesting is unbalanced")
        if stack or len(application_ends) != 1:
            raise ValueError("Application metadata requires exactly one application")
        return application_ends[0]

    def add_notification_open_activity(self) -> None:
        """Use the pinned Unity notification module's supported activity override."""
        if self.notification_open_activity() is not None:
            raise ValueError("Preserve existing notification activity metadata rather than overwriting it")
        application_end = self._application_end_index()
        tag = self.intern("meta-data")
        start = Chunk(0x102, struct.pack("<HHIII", 0x102, 16, 36, 0, NONE) +
                      struct.pack("<IIHHHHHH", NONE, tag, 20, 20, 0, 0, 0, 0))
        self.set_attribute(start, "name", NOTIFICATION_ACTIVITY_METADATA, resource_id=0x01010003)
        self.set_attribute(start, "value", CLONE_LAUNCHER_ACTIVITY, resource_id=0x01010024)
        end = Chunk(0x103, struct.pack("<HHIII", 0x103, 16, 24, 0, NONE) + struct.pack("<II", NONE, tag))
        self.chunks[application_end:application_end] = [start, end]
        if self.notification_open_activity() != CLONE_LAUNCHER_ACTIVITY:
            raise ValueError("Inserted notification activity metadata failed validation")

    def sdk_direct_mode_metadata(self) -> bool | None:
        """Read only the exact application-level SDK boolean, rejecting ambiguity."""
        stack, found = [], []
        for index, chunk in enumerate(self.chunks):
            if chunk.kind == 0x102:
                namespace, tag, attrs, _ = self.start(chunk)
                tag_name = self.strings[tag]
                names = [attr for attr in attrs if self.strings[attr.name] == "name"]
                if tag_name == "meta-data" and any(self.text(attr) == SDK_METADATA for attr in names):
                    name_attrs = [attr for attr in names if attr.namespace != NONE and
                                  self.strings[attr.namespace] == ANDROID_URI]
                    value_attrs = [attr for attr in attrs if self.strings[attr.name] == "value"]
                    if (namespace != NONE or tuple(stack) != ("manifest", "application") or len(attrs) != 2 or
                            len(name_attrs) != 1 or len(names) != 1 or len(value_attrs) != 1):
                        raise ValueError("SDK metadata must be one unambiguous application child")
                    if (index + 1 >= len(self.chunks) or self.chunks[index + 1].kind != 0x103 or
                            struct.unpack_from("<II", self.chunks[index + 1].data, 16) != (NONE, tag)):
                        raise ValueError("SDK metadata must be an exact leaf element")
                    name_attr, value_attr = name_attrs[0], value_attrs[0]
                    if (value_attr.namespace == NONE or self.strings[value_attr.namespace] != ANDROID_URI or
                            name_attr.data_type != STRING or value_attr.data_type != BOOLEAN or
                            value_attr.raw_value != NONE or value_attr.data not in (0, NONE)):
                        raise ValueError("SDK metadata must contain an exact Android Boolean")
                    for attr, expected_id in ((name_attr, 0x01010003), (value_attr, 0x01010024)):
                        if attr.name >= len(self.resource_ids) or self.resource_ids[attr.name] != expected_id:
                            raise ValueError("SDK metadata has an invalid Android attribute resource ID")
                    found.append(value_attr.data == NONE)
                stack.append(tag_name)
            elif chunk.kind == 0x103:
                tag_name = self.strings[struct.unpack_from("<I", chunk.data, 20)[0]]
                if not stack or stack.pop() != tag_name:
                    raise ValueError("Manifest element nesting is unbalanced")
        if stack or len(found) > 1:
            raise ValueError("SDK metadata is duplicated or manifest nesting is unbalanced")
        return found[0] if found else None

    def add_sdk_direct_mode_metadata(self) -> None:
        """Insert the one clone SDK opt-in; original metadata is never overwritten."""
        if self.sdk_direct_mode_metadata() is not None:
            raise ValueError("Preserve existing SDK metadata rather than overwriting it")
        application_end = self._application_end_index()
        tag = self.intern("meta-data")
        start = Chunk(0x102, struct.pack("<HHIII", 0x102, 16, 36, 0, NONE) +
                      struct.pack("<IIHHHHHH", NONE, tag, 20, 20, 0, 0, 0, 0))
        self.set_attribute(start, "name", SDK_METADATA, resource_id=0x01010003)
        self.set_attribute(start, "value", True, resource_id=0x01010024)
        end = Chunk(0x103, struct.pack("<HHIII", 0x103, 16, 24, 0, NONE) +
                    struct.pack("<II", NONE, tag))
        self.chunks[application_end:application_end] = [start, end]
        if self.sdk_direct_mode_metadata() is not True:
            raise ValueError("Inserted SDK metadata failed validation")

    def identity(self) -> dict:
        roots = []
        for chunk in self.chunks:
            if chunk.kind != 0x102:
                continue
            _, tag, attrs, _ = self.start(chunk)
            if self.strings[tag] == "manifest":
                roots.append({self.strings[attr.name]: self.text(attr) if attr.data_type == STRING else attr.data
                              for attr in attrs})
        if len(roots) != 1:
            raise ValueError("Expected one manifest identity")
        return roots[0]

    def coexistence(self, package: str, label: str, allow_network: bool, base: bool, *, sdk_mode: bool = False) -> dict:
        if type(sdk_mode) is not bool or sdk_mode and (not base or not allow_network or package != "com.heavenburnsred.seraph"):
            raise ValueError("SDK mode requires the explicit network-enabled clone base manifest")
        old = "com.heavenburnsred"
        changes = {old: package,
                   old + ".fileprovider": package + ".fileprovider",
                   old + ".adjust-lifecycle-provider": package + ".adjust-lifecycle-provider",
                   old + ".playgamesinitprovider": package + ".playgamesinitprovider",
                   old + ".firebaseinitprovider": package + ".firebaseinitprovider",
                   old + ".permission.C2D_MESSAGE": package + ".permission.C2D_MESSAGE",
                   old + ".DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION": package + ".DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION",
                   old + ".wfsiap": package + ".wfsiap",
                   "gamelib." + old: "gamelib." + package}
        self.strings = [changes.get(value, value) for value in self.strings]
        # Feature splits may introduce providers and app-owned permissions that
        # did not exist in the base APK. Rewrite these attributes, preserving
        # Java/JNI class namespaces and unrelated strings in the shared pool.
        for chunk in self.chunks:
            if chunk.kind != 0x102:
                continue
            _, tag, attrs, _ = self.start(chunk)
            tag_name = self.strings[tag]
            for attr in list(attrs):
                name = self.strings[attr.name]
                if attr.data_type != STRING:
                    continue
                value = self.text(attr)
                replacement = None
                if tag_name == "provider" and name == "authorities":
                    authorities = value.split(";")
                    if any(not item for item in authorities):
                        raise ValueError("Provider contains an empty authority")
                    replacement = ";".join(package + item[len(old):]
                                           if item == old or item.startswith(old + ".") else item
                                           for item in authorities)
                elif ((name == "name" and tag_name in ("permission", "permission-tree", "uses-permission")) or
                      name in ("permission", "readPermission", "writePermission", "process")):
                    if value == old or value.startswith(old + "."):
                        replacement = package + value[len(old):]
                if replacement is not None and replacement != value:
                    self.set_attribute(chunk, name, replacement)
        launchers = 0
        if base:
            result, skip = [], 0
            for chunk in self.chunks:
                if chunk.kind == 0x102:
                    _, tag, attrs, _ = self.start(chunk)
                    tag_name = self.strings[tag]
                    values = {self.strings[attr.name]: self.text(attr) for attr in attrs}
                    if tag_name == "uses-permission" and values.get("name") == "android.permission.INTERNET" and not allow_network:
                        skip = 1
                        continue
                    if skip:
                        skip += 1
                        continue
                    if tag_name == "application":
                        self.set_attribute(chunk, "label", label, resource_id=0x01010001)
                        if allow_network:
                            self.set_attribute(chunk, "usesCleartextTraffic", True, resource_id=0x010104EC)
                    if tag_name == "activity" and values.get("name") == "com.unity3d.player.UnityPlayerActivity":
                        self.set_attribute(chunk, "name", "org.seraph.offline.SeraphActivity", resource_id=0x01010003)
                        launchers += 1
                elif chunk.kind == 0x103 and skip:
                    skip -= 1
                    continue
                if not skip:
                    result.append(chunk)
            if skip or launchers != 1:
                raise ValueError("Expected exactly one Unity launcher and a balanced manifest")
            self.chunks = result
            self.add_game_activity()
            self.add_query(old)
            self.add_notification_open_activity()
            if sdk_mode:
                self.add_sdk_direct_mode_metadata()
        return {"package": package, "networkAllowed": allow_network if base else None,
                "sdkMode": sdk_mode if base else None, "launcherChanged": bool(launchers),
                "notificationOpenActivity": self.notification_open_activity() if base else None}

    def encode(self) -> bytes:
        body = bytearray()
        for chunk in self.chunks:
            if chunk.kind == 1:
                body.extend(self._strings_chunk())
            elif chunk.kind == 0x180:
                values = struct.pack(f"<{len(self.resource_ids)}I", *self.resource_ids)
                body.extend(struct.pack("<HHI", 0x180, 8, 8 + len(values)) + values)
            else:
                body.extend(chunk.data)
        return struct.pack("<HHI", 3, 8, 8 + len(body)) + body

