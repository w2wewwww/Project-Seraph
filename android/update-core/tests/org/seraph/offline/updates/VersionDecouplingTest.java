package org.seraph.offline.updates;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.nio.ByteBuffer;
import java.nio.ByteOrder;
import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Arrays;
import java.util.List;
import java.util.zip.Adler32;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;
import org.json.JSONArray;
import org.json.JSONObject;

/** Runs with Android's real JSON parser; all writes stay in the explicit fixture directory. */
public final class VersionDecouplingTest {
    private static int checks;
    private static void yes(boolean value, String reason) throws Exception { UpdateContract.require(value, reason); checks++; }
    private static byte[] read(ZipFile archive, String member, int maximum) throws Exception {
        try (java.io.InputStream stream = archive.getInputStream(archive.getEntry(member))) { return UpdateContract.read(stream, maximum); }
    }
    private static void write(File root, String name, byte[] value) throws Exception {
        try (FileOutputStream stream = new FileOutputStream(new File(root, name))) { stream.write(value); stream.getFD().sync(); }
    }
    private static byte[] repairDex(byte[] bytes) throws Exception {
        byte[] digest = MessageDigest.getInstance("SHA-1").digest(Arrays.copyOfRange(bytes, 32, bytes.length));
        System.arraycopy(digest, 0, bytes, 12, 20); Adler32 adler = new Adler32(); adler.update(bytes, 12, bytes.length - 12);
        ByteBuffer.wrap(bytes).order(ByteOrder.LITTLE_ENDIAN).putInt(8, (int) adler.getValue()); return bytes;
    }
    private static void synthetic(File root) throws Exception {
        byte[] elf = new byte[512]; ByteBuffer data = ByteBuffer.wrap(elf).order(ByteOrder.LITTLE_ENDIAN);
        data.putInt(0, 0x464c457f); data.put(4, (byte) 2); data.put(5, (byte) 1); data.putShort(16, (short) 3); data.putShort(18, (short) 183);
        data.putLong(32, 64); data.putShort(54, (short) 56); data.putShort(56, (short) 1);
        data.putInt(64, 4); data.putLong(72, 128); data.putLong(96, 48);
        data.putInt(128, 4); data.putInt(132, 32); data.putInt(136, 3);
        elf[140] = 'G'; elf[141] = 'N'; elf[142] = 'U'; Arrays.fill(elf, 144, 176, (byte) 0xab);
        byte[] metadata = ByteBuffer.allocate(16).order(ByteOrder.LITTLE_ENDIAN).putInt(0xfab11baf).putInt(32).array();
        File apk = new File(root, "synthetic.apk");
        try (ZipOutputStream zip = new ZipOutputStream(new FileOutputStream(apk))) {
            zip.putNextEntry(new ZipEntry("lib/arm64-v8a/libil2cpp.so")); zip.write(elf); zip.closeEntry();
            zip.putNextEntry(new ZipEntry("assets/bin/Data/Managed/Metadata/global-metadata.dat")); zip.write(metadata); zip.closeEntry();
        }
        JSONObject actual = ProgramIdentity.inspect(Arrays.asList(apk), "2027.1-beta+2", 9001);
        yes(actual.getInt("metadataVersion") == 32 && actual.getString("il2cppBuildId").length() == 64, "unknown_program_descriptor");
        JSONObject selection = new JSONObject().put("schemaVersion", 1).put("kind", "seraph-resource-selection").put("package", UpdateContract.PACKAGE)
                .put("resourceVersion", "old.catalog+1").put("catalogId", repeat('a', 40)).put("catalogMd5", repeat('b', 32)).put("catalogSha256", repeat('c', 64));
        yes(UpdateContract.parseSelection(selection.toString().getBytes(StandardCharsets.UTF_8)).getString("resourceVersion").equals("old.catalog+1"), "resource_without_program_provenance");
        selection.put("programProfileId", "hbr-unregistered-source").put("programFingerprint", actual);
        yes(UpdateContract.parseSelection(selection.toString().getBytes(StandardCharsets.UTF_8)).has("programFingerprint"), "resource_provenance_not_binding");
        selection.put("resourceVersion", "../client");
        try { UpdateContract.parseSelection(selection.toString().getBytes(StandardCharsets.UTF_8)); throw new AssertionError("unsafe resource path accepted"); }
        catch (java.io.IOException expected) { checks++; }
        data.putInt(132, 4000); // Corrupt the GNU note while preserving the ZIP container.
        try (ZipOutputStream zip = new ZipOutputStream(new FileOutputStream(apk))) {
            zip.putNextEntry(new ZipEntry("lib/arm64-v8a/libil2cpp.so")); zip.write(elf); zip.closeEntry();
            zip.putNextEntry(new ZipEntry("assets/bin/Data/Managed/Metadata/global-metadata.dat")); zip.write(metadata); zip.closeEntry();
        }
        try { ProgramIdentity.inspect(Arrays.asList(apk), "2027.1-beta+2", 9001); throw new AssertionError("bad GNU note accepted"); }
        catch (java.io.IOException expected) { checks++; }
        yes(apk.delete(), "synthetic_cleanup");
    }
    private static String repeat(char value, int count) { char[] chars = new char[count]; Arrays.fill(chars, value); return new String(chars); }
    private static void run(String[] args) throws Exception {
        File root = new File(args[0]); JSONObject fixture;
        try (FileInputStream stream = new FileInputStream(new File(root, "fixture.json"))) { fixture = new JSONObject(new String(UpdateContract.read(stream, 65536), StandardCharsets.UTF_8)); }
        JSONArray paths = fixture.getJSONArray("apks"); List<File> files = new ArrayList<>();
        for (int i = 0; i < paths.length(); i++) files.add(new File(paths.getString(i)));
        JSONObject expected = fixture.getJSONObject("fingerprint");
        String part = args.length > 1 ? args[1] : "all";
        boolean describe = part.equals("all") || part.equals("describe"), manifests = part.equals("all") || part.equals("manifests");
        JSONObject actual = describe ? ProgramIdentity.inspect(files, expected.getString("versionName"), expected.getLong("versionCode")) : expected;
        yes(UpdateContract.sameFingerprint(actual, expected), "actual_program_descriptor_differs");
        System.out.println("stage=actual_program_described");
        JSONObject catalog = describe ? ProgramIdentity.catalog(files) : new JSONObject().put("resourceVersion", fixture.getString("resourceVersion")).put("assetHash", fixture.getString("assetHash"));
        yes(catalog.getString("resourceVersion").equals(fixture.getString("resourceVersion")) && catalog.getString("assetHash").equals(fixture.getString("assetHash")), "actual_catalog_descriptor_differs");
        JSONArray evidence = new JSONArray(); int sdk = 0;
        if (describe) synthetic(root);
        for (File file : files) if (!part.equals("describe")) try (ZipFile archive = new ZipFile(file)) {
            byte[] original = read(archive, "AndroidManifest.xml", 1024 * 1024); ManifestIdentity source = ManifestIdentity.read(original);
            boolean base = source.split == null || source.split.isEmpty(); String split = base ? "base" : source.split;
            if (part.equals("sdk") && !base) continue;
            JSONObject row = new JSONObject().put("split", split);
            if (manifests) {
            byte[] manifest = CloneManifest.rebuild(original, base); ManifestIdentity clone = ManifestIdentity.read(manifest); clone.requireClone(source.versionCode);
            System.out.println("stage=manifest_rebuilt split=" + split);
            yes(java.util.Objects.equals(source.versionName, clone.versionName) && source.dependencies.equals(clone.dependencies) &&
                    source.requiredTypes.equals(clone.requiredTypes) && source.providedTypes.equals(clone.providedTypes), "manifest_split_graph_changed");
            write(root, "manifest-" + split + ".bin", manifest);
            row.put("manifestSha256", UpdateContract.sha256(manifest));
            if (archive.getEntry("resources.arsc") != null) {
                byte[] arsc = read(archive, "resources.arsc", BinaryPatch.MAX_BYTES); byte[] rewritten = CloneResources.rebuild(arsc);
                yes(arsc.length == rewritten.length, "resource_ids_or_offsets_changed"); row.put("arscSha256", UpdateContract.sha256(rewritten));
                System.out.println("stage=resources_rebuilt split=" + split);
            }
            }
            java.util.Enumeration<? extends ZipEntry> entries = archive.entries();
            while (base && !part.equals("manifests") && entries.hasMoreElements()) {
                ZipEntry member = entries.nextElement(); if (!member.getName().matches("classes(?:[0-9]+)?\\.dex")) continue;
                System.out.println("stage=sdk_dex_inspection entry=" + member.getName());
                byte[] bytes = read(archive, member.getName(), BinaryPatch.MAX_BYTES); SdkDex.Result key;
                try { key = SdkDex.patch(bytes, false); }
                catch (java.io.IOException failure) { if ("sdk_rsa_generator_pattern_missing".equals(failure.getMessage())) { System.gc(); continue; } throw failure; }
                SdkDex.Result products = SdkDex.patch(bytes, true); sdk++;
                yes(UpdateContract.sha256(key.bytes).equals(fixture.getString("keyDexSha256")) && UpdateContract.sha256(products.bytes).equals(fixture.getString("productDexSha256")), "java_python_sdk_outputs_differ");
                SdkDex.verifyKey(key.bytes); checks++;
                byte[] stronger = bytes.clone(); ByteBuffer.wrap(stronger).order(ByteOrder.LITTLE_ENDIAN).putShort(key.keyOffset + 2, (short) 4096);
                yes(SdkDex.patch(repairDex(stronger), false).keyBits == 4096, "stronger_key_downgraded");
                byte[] broken = bytes.clone(); broken[24] ^= 1;
                try { SdkDex.patch(broken, false); throw new AssertionError("corrupt DEX accepted"); }
                catch (java.io.IOException rejected) { checks++; }
                row.put("sdkDex", member.getName()).put("keyOffset", key.keyOffset).put("productOffset", products.productOffset);
            }
            evidence.put(row);
        }
        if (manifests) yes(evidence.length() == files.size(), "complete_apk_manifest_count");
        if (part.equals("sdk") || part.equals("all")) yes(sdk == 1, "complete_sdk_count");
        JSONObject result = new JSONObject().put("passed", true).put("part", part).put("checks", checks).put("actualProgram", actual).put("catalog", catalog).put("splits", evidence);
        write(root, "result-" + part + ".json", result.toString().getBytes(StandardCharsets.UTF_8)); System.out.println(result);
    }
    public static void main(String[] args) {
        try { run(args); }
        catch (Throwable failure) { failure.printStackTrace(); System.exit(1); }
    }
}
