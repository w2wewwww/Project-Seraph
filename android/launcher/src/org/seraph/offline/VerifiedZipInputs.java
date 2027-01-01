package org.seraph.offline;

import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.ArrayList;
import java.util.Enumeration;
import java.util.HashSet;
import java.util.List;
import java.util.Set;
import java.util.zip.ZipEntry;
import java.util.zip.ZipFile;

/** Full file fingerprints in explicitly supplied installed APKs; no extraction. */
final class VerifiedZipInputs {
    static final class Input {
        final String label;
        final String member;
        final long bytes;
        final String sha256;
        final boolean stored;

        Input(String label, String member, long bytes, String sha256, boolean stored) {
            if (label == null || label.length() == 0 || !validMember(member) ||
                    bytes <= 0 || bytes > 256L * 1024 * 1024 || !lowerHex64(sha256)) {
                throw new IllegalArgumentException("invalid_fixed_input");
            }
            this.label = label;
            this.member = member;
            this.bytes = bytes;
            this.sha256 = sha256;
            this.stored = stored;
        }
    }

    static final class Result {
        final String[] labels;
        final String[] hashes;
        final String[] origins;

        Result(int count) {
            labels = new String[count];
            hashes = new String[count];
            origins = new String[count];
        }
    }

    private VerifiedZipInputs() {}

    private static boolean validMember(String member) {
        if (member == null || member.length() == 0 || member.contains("\\")) return false;
        for (String segment : member.split("/", -1))
            if (segment.length() == 0 || ".".equals(segment) || "..".equals(segment)) return false;
        return true;
    }

    private static void checkCancellation() throws IOException {
        if (Thread.currentThread().isInterrupted()) throw new IOException("verification_cancelled");
    }

    static boolean lowerHex64(String value) {
        if (value == null || value.length() != 64) return false;
        for (int i = 0; i < value.length(); i++) {
            char c = value.charAt(i);
            if (!((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f'))) return false;
        }
        return true;
    }

    static String digestHex(byte[] bytes) {
        final char[] alphabet = "0123456789abcdef".toCharArray();
        char[] result = new char[bytes.length * 2];
        for (int i = 0; i < bytes.length; i++) {
            int value = bytes[i] & 255;
            result[i * 2] = alphabet[value >>> 4];
            result[i * 2 + 1] = alphabet[value & 15];
        }
        return new String(result);
    }

    static Result verify(List<File> installedApks, Input[] inputs) throws IOException, NoSuchAlgorithmException {
        checkCancellation();
        if (installedApks == null || installedApks.isEmpty() || installedApks.size() > 32 ||
                inputs == null || inputs.length == 0 || inputs.length > 8) {
            throw new IllegalArgumentException("invalid_input_set");
        }
        Set<String> inputMembers = new HashSet<>();
        Set<String> inputLabels = new HashSet<>();
        for (Input input : inputs) {
            if (input == null || !inputMembers.add(input.member) || !inputLabels.add(input.label))
                throw new IllegalArgumentException("duplicate_fixed_input");
        }
        Result result = new Result(inputs.length);
        int[] matches = new int[inputs.length];
        Set<String> seenApks = new HashSet<>();
        List<ZipFile> archives = new ArrayList<>();
        List<String> paths = new ArrayList<>();
        try {
            for (File apk : installedApks) {
                checkCancellation();
                if (apk == null || !apk.isFile()) throw new IOException("installed_apk_unavailable");
                String path = apk.getCanonicalPath();
                if (!seenApks.add(path)) throw new IOException("duplicate_installed_apk");
                archives.add(new ZipFile(apk));
                paths.add(path);
            }
            // Count actual central-directory entries across every APK. A
            // getEntry(name) lookup alone can conceal duplicate ZIP members.
            for (int archiveIndex = 0; archiveIndex < archives.size(); archiveIndex++) {
                ZipFile archive = archives.get(archiveIndex);
                Enumeration<? extends ZipEntry> members = archive.entries();
                while (members.hasMoreElements()) {
                    checkCancellation();
                    ZipEntry member = members.nextElement();
                    for (int inputIndex = 0; inputIndex < inputs.length; inputIndex++) {
                        Input expected = inputs[inputIndex];
                        if (!expected.member.equals(member.getName())) continue;
                        if (++matches[inputIndex] != 1) throw new IOException("duplicate_verified_member");
                        if (member.isDirectory() || member.getSize() != expected.bytes ||
                                expected.stored && member.getMethod() != ZipEntry.STORED)
                            throw new IOException("verified_member_contract_mismatch");
                        MessageDigest hash = MessageDigest.getInstance("SHA-256");
                        byte[] buffer = new byte[65536];
                        long total = 0;
                        try (InputStream stream = archive.getInputStream(member)) {
                            int count;
                            while ((count = stream.read(buffer)) != -1) {
                                if (Thread.currentThread().isInterrupted()) throw new IOException("verification_cancelled");
                                if (count == 0) throw new IOException("verified_member_stalled");
                                if (count > expected.bytes - total) throw new IOException("verified_member_too_long");
                                hash.update(buffer, 0, count);
                                total += count;
                            }
                        }
                        String actual = digestHex(hash.digest());
                        if (total != expected.bytes || !actual.equals(expected.sha256))
                            throw new IOException("verified_member_fingerprint_mismatch");
                        result.labels[inputIndex] = expected.label;
                        result.hashes[inputIndex] = actual;
                        result.origins[inputIndex] = paths.get(archiveIndex) + "!/" + expected.member;
                    }
                }
            }
            for (int count : matches) if (count != 1) throw new IOException("verified_member_missing");
            checkCancellation();
            return result;
        } finally {
            IOException closeFailure = null;
            for (ZipFile archive : archives) {
                try { archive.close(); }
                catch (IOException error) { if (closeFailure == null) closeFailure = error; }
            }
            if (closeFailure != null) throw new IOException("installed_apk_close_failed", closeFailure);
        }
    }
}
