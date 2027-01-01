package org.seraph.offline.updates;

import java.io.ByteArrayOutputStream;
import java.io.DataOutputStream;
import java.io.File;
import java.nio.file.Files;
import java.security.MessageDigest;
import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;
import java.util.zip.ZipOutputStream;

/** Parsing boundaries plus retained-license/signature removal and native alignment checks. */
public final class LocalAdapterTest {
    private static int checks;
    private static void check(boolean value) { if (!value) throw new AssertionError("check " + checks); checks++; }
    private static byte[] patch(byte[] source, byte[] target, int[][] edits, byte[][] literal) throws Exception {
        ByteArrayOutputStream bytes = new ByteArrayOutputStream(); DataOutputStream out = new DataOutputStream(bytes);
        out.writeInt(0x53425031); out.writeInt(source.length); out.writeInt(target.length);
        out.write(MessageDigest.getInstance("SHA-256").digest(source)); out.write(MessageDigest.getInstance("SHA-256").digest(target)); out.writeInt(edits.length);
        for (int i = 0; i < edits.length; i++) { out.writeInt(edits[i][0]); out.writeInt(edits[i][1]); out.writeInt(literal[i].length); out.write(literal[i]); }
        return bytes.toByteArray();
    }
    private static void reject(byte[] source, byte[] patch) throws Exception {
        try { BinaryPatch.apply(source, patch); throw new AssertionError("accepted invalid patch"); }
        catch (java.io.IOException expected) { checks++; }
    }
    private static int u16(byte[] bytes, int offset) { return (bytes[offset] & 255) | ((bytes[offset+1] & 255) << 8); }
    private static long u32(byte[] bytes, int offset) { return Integer.toUnsignedLong(java.nio.ByteBuffer.wrap(bytes, offset, 4).order(java.nio.ByteOrder.LITTLE_ENDIAN).getInt()); }
    public static void main(String[] args) throws Exception {
        byte[] source = "abcdef".getBytes("UTF-8"), target = "abXYef!".getBytes("UTF-8");
        byte[] valid = patch(source, target, new int[][]{{2,2},{6,0}}, new byte[][]{{'X','Y'},{'!'}});
        check(Arrays.equals(BinaryPatch.apply(source, valid), target));
        check(Arrays.equals(BinaryPatch.apply(source, patch(source, source, new int[0][], new byte[0][])), source));
        for (int at : new int[]{0,4,8,12,44,76,80,84,88,valid.length-1}) {
            byte[] bad = valid.clone(); bad[at] ^= 127; reject(source, bad);
        }
        reject(source, Arrays.copyOf(valid, valid.length-1)); reject(source, Arrays.copyOf(valid, valid.length+1)); reject(new byte[]{1,2,3}, valid);
        reject(source, patch(source, source, new int[][]{{3,2},{2,1}}, new byte[][]{{'d','e'},{'c'}}));
        File directory = new File(args[0]); if (!directory.exists() && !directory.mkdirs()) throw new java.io.IOException("test directory");
        File original = new File(directory, "original.apk"), output = new File(directory, "rebuilt.apk");
        try (ZipOutputStream zip = new ZipOutputStream(Files.newOutputStream(original.toPath()))) {
            for (String name : new String[]{"AndroidManifest.xml", "META-INF/MANIFEST.MF", "META-INF/CERT.RSA", "META-INF/LICENSE.txt", "assets/stamp-cert-sha256"}) {
                zip.putNextEntry(new ZipEntry(name)); zip.write(("original " + name).getBytes("UTF-8")); zip.closeEntry();
            }
        }
        Map<String,byte[]> replacements = new LinkedHashMap<>(), additions = new LinkedHashMap<>();
        replacements.put("AndroidManifest.xml", new byte[]{1,2,3,4,5}); additions.put("lib/arm64-v8a/libseraph_bootstrap.so", new byte[17123]);
        StoredApk.rebuild(original, output, replacements, additions);
        try (ZipFile zip = new ZipFile(output)) {
            check(zip.getEntry("META-INF/MANIFEST.MF") == null); check(zip.getEntry("META-INF/CERT.RSA") == null);
            check(zip.getEntry("META-INF/LICENSE.txt") != null); check(zip.getEntry("assets/stamp-cert-sha256") != null);
            check(zip.getEntry("lib/arm64-v8a/libseraph_bootstrap.so").getMethod() == ZipEntry.STORED);
        }
        byte[] rebuilt = Files.readAllBytes(output.toPath()); int cursor = 0;
        while (u32(rebuilt,cursor) == 0x04034b50L) {
            int names = u16(rebuilt,cursor+26), extra = u16(rebuilt,cursor+28), data = cursor+30+names+extra;
            String name = new String(rebuilt,cursor+30,names,"UTF-8");
            check(data % (name.endsWith(".so") ? 16384 : 4) == 0); cursor = data+(int)u32(rebuilt,cursor+18);
        }
        for (String name : new String[]{"../outside", "/absolute", "a/../outside", "a\\outside"}) {
            File dest = new File(directory,"bad-"+checks+".apk");
            try { StoredApk.rebuild(original,dest,Collections.emptyMap(),Collections.singletonMap(name,new byte[]{1})); throw new AssertionError("path accepted"); }
            catch (java.io.IOException rejected) { checks++; }
        }
        System.out.println("LocalAdapterTest checks="+checks+" passed");
    }
}
