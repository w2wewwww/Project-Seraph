package org.seraph.offline.updates;

import java.io.ByteArrayOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.Comparator;
import java.util.List;

/** Structural clone manifest editing. String indices, resource IDs and component classes survive. */
public final class CloneManifest {
    private static final String OFFICIAL = "com.heavenburnsred", ANDROID = "http://schemas.android.com/apk/res/android";
    private static final String LAUNCHER = "org.seraph.offline.SeraphActivity", GAME = "org.seraph.offline.SeraphGameActivity";
    private final List<String> strings = new ArrayList<>();
    private final List<Integer> resources = new ArrayList<>();
    private final List<byte[]> chunks = new ArrayList<>();
    private int[] styleOffsets = new int[0]; private byte[] styles = new byte[0];
    private static ByteBuffer buffer(byte[] data) { return ByteBuffer.wrap(data).order(ByteOrder.LITTLE_ENDIAN); }
    private static int u16(byte[] data, int offset) { return buffer(data).getShort(offset) & 65535; }
    private static int i32(byte[] data, int offset) { return buffer(data).getInt(offset); }
    private static void i32(byte[] data, int offset, int value) { buffer(data).putInt(offset, value); }
    private int intern(String value) throws Exception {
        int index = strings.indexOf(value); if (index >= 0) return index;
        UpdateContract.require(strings.size() < 16384 && value.length() <= 8192, "clone_manifest_string_limit");
        strings.add(value); return strings.size() - 1;
    }
    private String string(int index) throws Exception {
        UpdateContract.require(index >= 0 && index < strings.size(), "clone_manifest_string_index"); return strings.get(index);
    }
    private String tag(byte[] chunk) throws Exception { return string(i32(chunk, 20)); }
    private List<byte[]> attributes(byte[] chunk) throws Exception {
        UpdateContract.require(u16(chunk, 0) == 0x102 && u16(chunk, 2) == 16 && chunk.length >= 36 &&
                u16(chunk, 24) == 20 && u16(chunk, 26) == 20 && chunk.length == 36 + u16(chunk, 28) * 20,
                "clone_manifest_attribute_layout");
        List<byte[]> result = new ArrayList<>();
        for (int i = 0; i < u16(chunk, 28); i++) result.add(Arrays.copyOfRange(chunk, 36 + i * 20, 56 + i * 20));
        return result;
    }
    private String text(byte[] attribute) throws Exception {
        return (attribute[15] & 255) == 3 ? string(i32(attribute, 16)) : null;
    }
    private String attribute(byte[] chunk, String name) throws Exception {
        String found = null;
        for (byte[] row : attributes(chunk)) if (name.equals(string(i32(row, 4)))) {
            UpdateContract.require(found == null, "clone_manifest_duplicate_attribute"); found = text(row);
        }
        return found;
    }
    private byte[] set(byte[] chunk, String name, Object value, String namespace, int resource) throws Exception {
        List<byte[]> rows = attributes(chunk); int ns = namespace == null ? -1 : intern(namespace), key = intern(name);
        if (resource != 0) {
            while (resources.size() <= key) resources.add(0);
            UpdateContract.require(resources.get(key) == 0 || resources.get(key) == resource, "clone_manifest_resource_id"); resources.set(key, resource);
        }
        ByteBuffer replacement = ByteBuffer.allocate(20).order(ByteOrder.LITTLE_ENDIAN);
        replacement.putInt(ns).putInt(key);
        if (value instanceof Boolean) replacement.putInt(-1).putShort((short) 8).put((byte) 0).put((byte) 18).putInt((Boolean) value ? -1 : 0);
        else { int index = intern((String) value); replacement.putInt(index).putShort((short) 8).put((byte) 0).put((byte) 3).putInt(index); }
        int selected = -1;
        for (int i = 0; i < rows.size(); i++) if (i32(rows.get(i), 0) == ns && i32(rows.get(i), 4) == key) {
            UpdateContract.require(selected == -1, "clone_manifest_duplicate_attribute"); selected = i;
        }
        if (selected == -1) rows.add(replacement.array()); else rows.set(selected, replacement.array());
        List<byte[]> original = new ArrayList<>(rows);
        rows.sort(Comparator.comparingLong(row -> { int index = i32(row, 4); return (index < resources.size() ? resources.get(index) : 0) & 0xffffffffL; }));
        byte[] result = Arrays.copyOf(chunk, 36 + rows.size() * 20); i32(result, 4, result.length); buffer(result).putShort(28, (short) rows.size());
        for (int at : new int[]{30, 32, 34}) {
            int previous = u16(chunk, at); UpdateContract.require(previous <= original.size(), "clone_manifest_special_index");
            buffer(result).putShort(at, (short) (previous == 0 ? 0 : rows.indexOf(original.get(previous - 1)) + 1));
        }
        for (int i = 0; i < rows.size(); i++) System.arraycopy(rows.get(i), 0, result, 36 + i * 20, 20);
        return result;
    }
    private byte[] start(String name) throws Exception {
        ByteBuffer value = ByteBuffer.allocate(36).order(ByteOrder.LITTLE_ENDIAN);
        value.putShort((short) 0x102).putShort((short) 16).putInt(36).putInt(0).putInt(-1).putInt(-1).putInt(intern(name));
        value.putShort((short) 20).putShort((short) 20); return value.array();
    }
    private byte[] end(String name) throws Exception {
        ByteBuffer value = ByteBuffer.allocate(24).order(ByteOrder.LITTLE_ENDIAN);
        value.putShort((short) 0x103).putShort((short) 16).putInt(24).putInt(0).putInt(-1).putInt(-1).putInt(intern(name)); return value.array();
    }
    private CloneManifest(byte[] source) throws Exception {
        ManifestIdentity.read(source); ByteBuffer data = buffer(source);
        for (int offset = 8; offset < source.length;) {
            int kind = u16(source, offset), size = data.getInt(offset + 4), header = u16(source, offset + 2);
            byte[] chunk = Arrays.copyOfRange(source, offset, offset + size);
            if (kind == 1) {
                strings.addAll(Arrays.asList(ManifestIdentity.pool(source, data, offset, header, size)));
                int count = data.getInt(offset + 8), styleCount = data.getInt(offset + 12), styleStart = data.getInt(offset + 24);
                styleOffsets = new int[styleCount]; for (int i = 0; i < styleCount; i++) styleOffsets[i] = data.getInt(offset + header + count * 4 + i * 4);
                if (styleCount > 0) styles = Arrays.copyOfRange(chunk, styleStart, chunk.length);
            } else if (kind == 0x180) {
                UpdateContract.require(header == 8 && (size - 8) % 4 == 0, "clone_manifest_resource_map");
                for (int at = 8; at < size; at += 4) resources.add(i32(chunk, at));
            }
            chunks.add(chunk); offset += size;
        }
    }
    private int closing(String name) throws Exception {
        int result = -1;
        for (int i = 0; i < chunks.size(); i++) if (u16(chunks.get(i), 0) == 0x103 && tag(chunks.get(i)).equals(name)) {
            UpdateContract.require(result == -1, "clone_manifest_duplicate_container"); result = i;
        }
        UpdateContract.require(result >= 0, "clone_manifest_missing_container"); return result;
    }
    private void metadata(String name, Object value) throws Exception {
        for (byte[] chunk : chunks) if (u16(chunk, 0) == 0x102 && tag(chunk).equals("meta-data"))
            UpdateContract.require(!name.equals(attribute(chunk, "name")), "clone_manifest_existing_metadata:" + name);
        byte[] child = set(start("meta-data"), "name", name, ANDROID, 0x01010003);
        child = set(child, "value", value, ANDROID, 0x01010024);
        chunks.addAll(closing("application"), Arrays.asList(child, end("meta-data")));
    }
    private void edit(boolean base) throws Exception {
        int launcher = -1;
        for (int i = 0; i < chunks.size(); i++) {
            byte[] chunk = chunks.get(i); if (u16(chunk, 0) != 0x102) continue;
            String tag = tag(chunk);
            for (byte[] row : attributes(chunk)) {
                String name = string(i32(row, 4)), value = text(row), replacement = null; if (value == null) continue;
                if (tag.equals("manifest") && name.equals("package")) replacement = UpdateContract.PACKAGE;
                else if (tag.equals("provider") && name.equals("authorities")) {
                    StringBuilder output = new StringBuilder();
                    for (String authority : value.split(";", -1)) {
                        UpdateContract.require(authority.equals(OFFICIAL) || authority.startsWith(OFFICIAL + "."), "clone_provider_namespace");
                        if (output.length() > 0) output.append(';'); output.append(UpdateContract.PACKAGE).append(authority.substring(OFFICIAL.length()));
                    }
                    replacement = output.toString();
                } else if (name.equals("permission") || name.equals("readPermission") || name.equals("writePermission") || name.equals("process") ||
                        name.equals("name") && (tag.equals("permission") || tag.equals("permission-tree") || tag.equals("uses-permission"))) {
                    if (value.equals(OFFICIAL) || value.startsWith(OFFICIAL + ".")) replacement = UpdateContract.PACKAGE + value.substring(OFFICIAL.length());
                } else if (value.equals("gamelib." + OFFICIAL)) replacement = "gamelib." + UpdateContract.PACKAGE;
                if (replacement != null) chunk = set(chunk, name, replacement, i32(row, 0) == -1 ? null : string(i32(row, 0)), 0);
            }
            if (base && tag.equals("application")) {
                chunk = set(chunk, "label", "Seraph 共存客户端", ANDROID, 0x01010001);
                chunk = set(chunk, "usesCleartextTraffic", true, ANDROID, 0x010104ec);
            }
            if (base && tag.equals("activity") && "com.unity3d.player.UnityPlayerActivity".equals(attribute(chunk, "name"))) {
                UpdateContract.require(launcher == -1, "clone_manifest_multiple_unity_launchers"); launcher = i;
                chunk = set(chunk, "name", LAUNCHER, ANDROID, 0x01010003);
            }
            chunks.set(i, chunk);
        }
        if (!base) return;
        UpdateContract.require(launcher >= 0, "clone_manifest_unity_launcher_missing");
        byte[] game = set(chunks.get(launcher), "name", GAME, ANDROID, 0x01010003);
        game = set(game, "exported", false, ANDROID, 0x01010010);
        List<byte[]> activity = new ArrayList<>(); activity.add(game); int depth = 1, skip = 0, after = -1;
        for (int i = launcher + 1; i < chunks.size(); i++) {
            byte[] chunk = chunks.get(i); int kind = u16(chunk, 0);
            if (kind == 0x102) { depth++; if (skip > 0 || tag(chunk).equals("intent-filter")) { skip++; continue; } }
            if (kind == 0x103) { depth--; if (skip > 0) { skip--; continue; } }
            activity.add(chunk); if (depth == 0) { after = i + 1; break; }
        }
        UpdateContract.require(after >= 0 && skip == 0, "clone_manifest_activity_nesting"); chunks.addAll(after, activity);
        metadata("skip_decryption", true); metadata("custom_notification_android_activity", LAUNCHER);
        byte[] query = set(start("package"), "name", OFFICIAL, ANDROID, 0x01010003);
        boolean added = false;
        for (int i = 0; i < chunks.size(); i++) if (u16(chunks.get(i), 0) == 0x103 && tag(chunks.get(i)).equals("queries")) {
            chunks.addAll(i, Arrays.asList(query, end("package"))); added = true; break;
        }
        if (!added) chunks.addAll(closing("manifest"), Arrays.asList(start("queries"), query, end("package"), end("queries")));
    }
    private byte[] encode() throws Exception {
        ByteArrayOutputStream content = new ByteArrayOutputStream();
        for (byte[] chunk : chunks) {
            int kind = u16(chunk, 0);
            if (kind == 1) {
                ByteArrayOutputStream text = new ByteArrayOutputStream(); int[] offsets = new int[strings.size()];
                for (int i = 0; i < strings.size(); i++) {
                    offsets[i] = text.size(); byte[] value = strings.get(i).getBytes(StandardCharsets.UTF_16LE);
                    text.write(buffer(new byte[2]).putShort((short) (value.length / 2)).array()); text.write(value); text.write(new byte[2]);
                }
                while (text.size() % 4 != 0) text.write(0);
                int start = 28 + 4 * (offsets.length + styleOffsets.length), size = start + text.size() + styles.length;
                ByteBuffer pool = ByteBuffer.allocate(size).order(ByteOrder.LITTLE_ENDIAN);
                pool.putShort((short) 1).putShort((short) 28).putInt(size).putInt(offsets.length).putInt(styleOffsets.length).putInt(0).putInt(start)
                        .putInt(styles.length == 0 ? 0 : start + text.size());
                for (int offset : offsets) pool.putInt(offset); for (int offset : styleOffsets) pool.putInt(offset);
                pool.put(text.toByteArray()).put(styles); content.write(pool.array());
            } else if (kind == 0x180) {
                ByteBuffer map = ByteBuffer.allocate(8 + resources.size() * 4).order(ByteOrder.LITTLE_ENDIAN);
                map.putShort((short) kind).putShort((short) 8).putInt(map.capacity()); for (int id : resources) map.putInt(id); content.write(map.array());
            } else content.write(chunk);
        }
        ByteBuffer header = ByteBuffer.allocate(8).order(ByteOrder.LITTLE_ENDIAN); header.putShort((short) 3).putShort((short) 8).putInt(content.size() + 8);
        ByteArrayOutputStream result = new ByteArrayOutputStream(); result.write(header.array()); result.write(content.toByteArray()); return result.toByteArray();
    }
    public static byte[] rebuild(byte[] source, boolean base) throws Exception {
        ManifestIdentity original = ManifestIdentity.read(source);
        UpdateContract.require(OFFICIAL.equals(original.packageName), "clone_manifest_source_package");
        CloneManifest editor = new CloneManifest(source); editor.edit(base); byte[] result = editor.encode();
        ManifestIdentity actual = ManifestIdentity.read(result); actual.requireClone(original.versionCode);
        UpdateContract.require(java.util.Objects.equals(original.split, actual.split) && original.dependencies.equals(actual.dependencies) &&
                original.requiredTypes.equals(actual.requiredTypes) && original.providedTypes.equals(actual.providedTypes), "clone_manifest_split_graph_changed");
        return result;
    }
}
