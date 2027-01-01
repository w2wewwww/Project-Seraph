package org.seraph.offlinehelper;

import java.util.ArrayList;
import java.util.Arrays;
import java.util.Base64;
import java.util.HashSet;
import java.util.List;
import java.util.Locale;
import java.util.Set;
import java.nio.charset.StandardCharsets;

/** Versioned, bounded configuration shared by the in-game panel and native runtime. */
public final class ConfigModel {
    public static final String MODULE = "org.seraph.offlinehelper";
    public static final String TARGET = "com.heavenburnsred.seraph";
    public static final String PREFS = "offlinehelper";
    public static final String KEY = "config";
    private static final String PREFERENCE_PREFIX = "SERAPH-OH-PREF/1:";
    public boolean enabled, stats, dungeon, arcade, arcadeOverride;
    public int sp, power = 1500, endurance = 1500;
    public String origin = "http://127.0.0.1:18443";
    public final List<Row> rows = new ArrayList<>();

    public static final class Row {
        public int deck, position;
        public long id;
        public boolean enabled;
        public final int[] values = new int[8];
    }
    public static final int CAPTURE_ALL = Integer.MIN_VALUE;
    public static final int MAXIMUM_DECKS = 64;
    public static boolean validDeck(int deck) { return deck != CAPTURE_ALL; }

    private static long deckNumber(String text) {
        boolean negative = text.startsWith("-");
        long value = number(negative ? text.substring(1) : text);
        if (value > Integer.MAX_VALUE || (negative && value == 0)) throw new IllegalArgumentException("队伍编号无效");
        return negative ? -value : value;
    }

    private static long number(String text) {
        if (!text.matches("0|[1-9][0-9]{0,18}")) throw new IllegalArgumentException("数字格式无效");
        try { return Long.parseLong(text); }
        catch (NumberFormatException error) { throw new IllegalArgumentException("数字超出范围", error); }
    }

    public static String localOrigin(String input) {
        if (input == null || input.length() > 256 || input.isEmpty()) return "";
        for (int i = 0; i < input.length(); i++) {
            char ch = input.charAt(i);
            if (ch < 0x21 || ch > 0x7e || " @?#\\".indexOf(ch) >= 0) return "";
        }
        String text = input.toLowerCase(Locale.ROOT);
        int start = text.startsWith("http://") ? 7 : text.startsWith("https://") ? 8 : 0;
        if (start == 0) return "";
        int slash = text.indexOf('/', start);
        String authority = text.substring(start, slash < 0 ? text.length() : slash);
        String host, port = "";
        if (authority.startsWith("[::1]")) {
            host = "[::1]";
            if (authority.length() > 5) {
                if (authority.charAt(5) != ':') return "";
                port = authority.substring(6);
            }
        } else {
            int colon = authority.indexOf(':');
            host = colon < 0 ? authority : authority.substring(0, colon);
            if (colon >= 0) port = authority.substring(colon + 1);
            if (!host.equals("localhost") && !host.equals("127.0.0.1")) return "";
        }
        if (authority.endsWith(":")) return "";
        if (port.isEmpty()) port = start == 7 ? "80" : "443";
        else {
            if (!port.matches("[0-9]{1,5}")) return "";
            int value = Integer.parseInt(port);
            if (value == 0 || value > 65535) return "";
            port = Integer.toString(value);
        }
        return text.substring(0, start) + host + ":" + port;
    }

    public void validate() {
        if (localOrigin(origin).isEmpty()) throw new IllegalArgumentException("服务地址必须是本机 HTTP/HTTPS 地址");
        if (sp < 0 || sp > 2 || power < 0 || power > 1000000 || endurance < 0 || endurance > 1000000 || rows.size() > 6 * MAXIMUM_DECKS)
            throw new IllegalArgumentException("辅助参数超出范围");
        Set<String> positions = new HashSet<>(), styles = new HashSet<>();
        Set<Integer> decks = new HashSet<>();
        for (Row row : rows) {
            if (!validDeck(row.deck) || row.position < 0 || row.position >= 6 || row.id < 0 || (row.enabled && row.id == 0))
                throw new IllegalArgumentException("队伍、位置或风格 ID 无效");
            decks.add(row.deck);
            if (decks.size() > MAXIMUM_DECKS) throw new IllegalArgumentException("队伍数量超过限制");
            if (!positions.add(row.deck + ":" + row.position) || (row.id > 0 && !styles.add(row.deck + ":" + row.id)))
                throw new IllegalArgumentException("同一队伍的位置或风格 ID 重复");
            for (int i = 0; i < 8; i++) {
                int min = i < 2 && row.id > 0 ? 1 : 0, max = i < 2 ? 10000000 : 1000000;
                if (row.values[i] < min || row.values[i] > max) throw new IllegalArgumentException("属性值超出范围");
            }
        }
    }

    public String encode() {
        validate();
        StringBuilder out = new StringBuilder("SERAPH-OH/1\n");
        out.append("enabled=").append(enabled ? 1 : 0).append('\n');
        out.append("origin=").append(origin).append('\n');
        out.append("stats=").append(stats ? 1 : 0).append('\n');
        out.append("sp=").append(sp).append('\n');
        out.append("dungeon=").append(dungeon ? 1 : 0).append('\n');
        out.append("arcade=").append(arcade ? 1 : 0).append('\n');
        out.append("arcadeOverride=").append(arcadeOverride ? 1 : 0).append('\n');
        out.append("power=").append(power).append('\n');
        out.append("endurance=").append(endurance).append('\n');
        for (Row row : rows) {
            out.append("row=").append(row.deck).append(',').append(row.position).append(',').append(row.id).append(',').append(row.enabled ? 1 : 0);
            for (int value : row.values) out.append(',').append(value);
            out.append('\n');
        }
        return out.toString();
    }

    /** A single XML text line avoids indentation being appended to a multiline preference. */
    public String preferenceValue() {
        return PREFERENCE_PREFIX + Base64.getEncoder().encodeToString(encode().getBytes(StandardCharsets.US_ASCII));
    }

    public static ConfigModel fromPreferenceValue(String value) {
        if (value == null || value.isEmpty() || value.length() > 90000)
            throw new IllegalArgumentException("共享设置长度无效");
        String envelope = value.trim();
        if (envelope.startsWith(PREFERENCE_PREFIX)) {
            String payload = envelope.substring(PREFERENCE_PREFIX.length());
            byte[] bytes;
            try { bytes = Base64.getDecoder().decode(payload); }
            catch (IllegalArgumentException error) { throw new IllegalArgumentException("共享设置编码无效", error); }
            if (bytes.length > 65536 || !Base64.getEncoder().encodeToString(bytes).equals(payload))
                throw new IllegalArgumentException("共享设置编码无效");
            for (byte raw : bytes) if ((raw & 0xff) > 0x7e)
                throw new IllegalArgumentException("共享设置含有非法字符");
            return decode(new String(bytes, StandardCharsets.US_ASCII));
        }
        // Retain previously saved plain configurations. Only a separate final XML
        // indentation line is removed; whitespace in fields still fails validation.
        int end = value.length();
        while (end > 0 && (value.charAt(end - 1) == ' ' || value.charAt(end - 1) == '\t')) end--;
        String legacy = end != value.length() && end > 0 && value.charAt(end - 1) == '\n'
                ? value.substring(0, end) : value;
        return decode(legacy);
    }

    public static ConfigModel decode(String text) {
        if (text == null || text.isEmpty() || text.length() > 65536) throw new IllegalArgumentException("设置内容长度无效");
        for (int i = 0; i < text.length(); i++) {
            char ch = text.charAt(i);
            if ((ch < 0x20 && ch != '\n') || ch > 0x7e) throw new IllegalArgumentException("设置含有非法字符");
        }
        String[] lines = text.split("\n", -1);
        if (!lines[0].equals("SERAPH-OH/1")) throw new IllegalArgumentException("设置版本不受支持");
        ConfigModel model = new ConfigModel();
        Set<String> seen = new HashSet<>();
        for (int i = 1; i < lines.length; i++) {
            if (i == lines.length - 1 && lines[i].isEmpty()) break;
            int split = lines[i].indexOf('=');
            if (split <= 0) throw new IllegalArgumentException("设置格式无效");
            String key = lines[i].substring(0, split), value = lines[i].substring(split + 1);
            if (key.equals("row")) {
                String[] columns = value.split(",", -1);
                if (columns.length != 12) throw new IllegalArgumentException("属性行列数无效");
                long[] values = new long[12];
                for (int j = 0; j < values.length; j++) values[j] = j == 0 ? deckNumber(columns[j]) : number(columns[j]);
                if (values[1] > 5 || values[3] > 1 || model.rows.size() >= 6 * MAXIMUM_DECKS) throw new IllegalArgumentException("属性行无效");
                Row row = new Row();
                row.deck = (int) values[0]; row.position = (int) values[1]; row.id = values[2]; row.enabled = values[3] == 1;
                for (int j = 0; j < 8; j++) {
                    if (values[j + 4] > Integer.MAX_VALUE) throw new IllegalArgumentException("属性值超出范围");
                    row.values[j] = (int) values[j + 4];
                }
                model.rows.add(row);
                continue;
            }
            if (!seen.add(key)) throw new IllegalArgumentException("重复设置项");
            if (key.equals("origin")) { model.origin = value; continue; }
            long raw = number(value);
            if (raw > Integer.MAX_VALUE) throw new IllegalArgumentException("设置值超出范围");
            int integer = (int) raw;
            switch (key) {
                case "sp": model.sp = integer; break;
                case "power": model.power = integer; break;
                case "endurance": model.endurance = integer; break;
                default:
                    if (integer > 1) throw new IllegalArgumentException("开关值无效");
                    switch (key) {
                        case "enabled": model.enabled = integer == 1; break;
                        case "stats": model.stats = integer == 1; break;
                        case "dungeon": model.dungeon = integer == 1; break;
                        case "arcade": model.arcade = integer == 1; break;
                        case "arcadeOverride": model.arcadeOverride = integer == 1; break;
                        default: throw new IllegalArgumentException("未知设置项");
                    }
            }
        }
        if (!seen.equals(new HashSet<>(Arrays.asList("enabled", "origin", "stats", "sp", "dungeon", "arcade", "arcadeOverride", "power", "endurance"))))
            throw new IllegalArgumentException("缺少设置项");
        model.validate();
        return model;
    }

    public void disableAll() {
        enabled = false; stats = false; sp = 0; dungeon = false; arcade = false; arcadeOverride = false;
    }
}
