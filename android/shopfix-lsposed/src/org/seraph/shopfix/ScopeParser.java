package org.seraph.shopfix;

import java.net.URI;
import java.time.LocalDateTime;
import java.time.ZoneOffset;
import java.time.format.DateTimeFormatter;
import java.time.format.ResolverStyle;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Set;

final class ScopeParser {
    static final int POOLS = 0, PACKS = 1, EVENTS = 2, EXCHANGES = 3, CLOCK = 4;
    static final String[] PATHS = {"lottery-shops", "shop-packs", "events", "exchange-shops", "server-clock"};
    static final String[] NAMES = {"卡池", "礼包", "活动", "交换所", "服务器日历"};
    static final DateTimeFormatter TIME = DateTimeFormatter.ofPattern("uuuu-MM-dd HH:mm:ss").withResolverStyle(ResolverStyle.STRICT);
    static final class Sample {
        final long nowMs, realMs, revision, received, latency;
        Sample(String json, long received, long latency) {
            Map<String, Object> row = Json.parse(json);
            if (!Json.flag(row, "ok") || Json.num(row, "schemaVersion") != 1) throw new IllegalArgumentException("时钟接口格式不匹配");
            nowMs = Json.num(row, "nowUnixMs"); realMs = Json.num(row, "realUnixMs"); revision = Json.num(row, "revision");
            long offset = Json.num(row, "offsetSeconds");
            if (nowMs < 946684800000L || nowMs > 253402300799000L || realMs < 946684800000L || realMs > 253402300799000L ||
                nowMs / 1000 != Json.num(row, "nowUnix") || realMs / 1000 != Json.num(row, "realUnix") ||
                offset < -3162240000L || offset > 3162240000L || nowMs - realMs != offset * 1000 || revision < 0 || latency < 0 || latency > 5000) throw new IllegalArgumentException("时钟数据超出范围");
            String mode = Json.text(row, "mode");
            if (!mode.equals("realtime") && !mode.equals("adjusted")) throw new IllegalArgumentException("时钟模式不匹配");
            this.received = received; this.latency = latency;
        }
        String header(int group, String origin, long elapsed) {
            long age = elapsed - received;
            if (age < 0 || age > 15000) throw new IllegalArgumentException("时钟样本已过期");
            return "S1\t" + group + "\t" + origin(origin) + "\t" + (nowMs + age) + "\t" + (realMs + age) + "\t" + revision + "\t" + latency;
        }
    }
    static String origin(String text) {
        try {
            URI uri = new URI(text);
            String host = uri.getHost();
            if (!("http".equals(uri.getScheme()) || "https".equals(uri.getScheme())) ||
                !("127.0.0.1".equals(host) || "[::1]".equals(host) || "::1".equals(host)) ||
                uri.getUserInfo() != null || uri.getQuery() != null || uri.getFragment() != null ||
                !(uri.getPath().isEmpty() || uri.getPath().equals("/")) || uri.getPort() < 1 || uri.getPort() > 65535) throw new IllegalArgumentException("请输入本机服务的完整地址");
            return uri.getScheme() + "://" + (host.contains(":") ? "[::1]" : host) + ":" + uri.getPort();
        } catch (java.net.URISyntaxException error) { throw new IllegalArgumentException("本机服务地址无效"); }
    }
    static String label(Object value) {
        String text = Json.string(value);
        if (text.isEmpty() || text.length() > 256 || !text.matches("[A-Za-z0-9_.:/-]+")) throw new IllegalArgumentException("主数据标签无效");
        return text;
    }
    static long time(String text, boolean utc) {
        if (text.isEmpty()) return 0;
        return LocalDateTime.parse(text.replace('/', '-'), TIME).toEpochSecond(utc ? ZoneOffset.UTC : ZoneOffset.ofHours(9));
    }
    private static String rule(Map<String, Object> row, boolean utc) {
        String mode = Json.text(row, "mode");
        if (mode.equals("open")) return "1\t0\t0";
        if (mode.equals("closed")) return "2\t0\t0";
        if (!mode.equals("window")) throw new IllegalArgumentException("排期模式无效");
        long open = time(Json.text(row, "openAt"), utc), close = time(Json.text(row, "closeAt"), utc);
        if ((open == 0 && close == 0) || (open != 0 && close != 0 && close < open)) throw new IllegalArgumentException("排期窗口无效");
        return "3\t" + open + "\t" + close;
    }
    private static List<Object> rows(Map<String, Object> root, String key, int limit) {
        List<Object> result = Json.array(root.get(key));
        if (result.size() > limit) throw new IllegalArgumentException("排期数量超出范围");
        return result;
    }
    static String parse(int group, String origin, String json, Sample sample, long elapsed) {
        if (group < 0 || group > CLOCK) throw new IllegalArgumentException("排期分组无效");
        StringBuilder wire = new StringBuilder(sample.header(group, origin, elapsed));
        if (group == CLOCK) return wire.toString();
        Map<String, Object> root = Json.parse(json);
        if (!Json.flag(root, "ok")) throw new IllegalArgumentException("本机服务拒绝排期读取");
        if (group == POOLS) pools(root, wire);
        else if (group == PACKS) packs(root, wire);
        else if (group == EVENTS) events(root, wire);
        else exchanges(root, wire);
        if (wire.length() > 4 * 1024 * 1024) throw new IllegalArgumentException("排期数据过大");
        return wire.toString();
    }
    private static void pools(Map<String, Object> root, StringBuilder wire) {
        Set<Long> seen = new HashSet<>();
        for (Object value : rows(root, "shops", 4096)) {
            Map<String, Object> row = Json.object(value); long id = Json.num(row, "id");
            if (id <= 0 || !seen.add(id)) throw new IllegalArgumentException("卡池标识重复或无效");
            String override = Json.text(row, "override"), status = Json.text(row, "status");
            boolean automatic = override.isEmpty();
            if (automatic && !(status.equals("open") || status.equals("always") && Json.flag(row, "open"))) continue;
            String window;
            if (override.equals("closed")) window = "2\t0\t0";
            else if (Json.flag(row, "customWindow")) {
                long open = time(Json.text(row, "openAt"), true), close = time(Json.text(row, "closeAt"), true);
                if ((open == 0 && close == 0) || (open != 0 && close != 0 && close < open)) throw new IllegalArgumentException("卡池窗口无效");
                window = "3\t" + open + "\t" + close;
            } else if (!automatic && !override.equals("open")) throw new IllegalArgumentException("卡池覆盖模式无效");
            else window = automatic ? "4\t0\t0" : "1\t0\t0";
            String release = Json.text(row, "releaseLabel");
            if (!release.isEmpty()) { release = label(release); if (release.equals("release.default")) release = ""; }
            wire.append("\np\t").append(id).append('\t').append(automatic ? 1 : 0).append('\t').append(window).append("\t1\t").append(release);
        }
    }
    private static long productId(Object value) {
        String text = Json.string(value);
        if (!text.matches("[1-9][0-9]{0,18}")) throw new IllegalArgumentException("礼包标识无效");
        return Long.parseLong(text);
    }
    private static void packs(Map<String, Object> root, StringBuilder wire) {
        Set<Long> active = new HashSet<>(), seen = new HashSet<>();
        Set<String> labelsSeen = new HashSet<>();
        for (Object value : rows(root, "active", 4096)) if (!active.add(productId(value))) throw new IllegalArgumentException("礼包开放集合重复");
        for (Object value : rows(root, "packs", 4096)) {
            Map<String, Object> row = Json.object(value); long id = productId(row.get("productId"));
            if (!seen.add(id)) throw new IllegalArgumentException("礼包重复");
            long limit = Json.num(row, "limitedCount"), bought = Json.num(row, "purchased");
            if (limit < 0 || bought < 0 || limit > Integer.MAX_VALUE || bought > Integer.MAX_VALUE)
                throw new IllegalArgumentException("礼包限购数据无效");
            String productLabel = "";
            Object rawLabel = row.get("productLabel");
            if (rawLabel != null) {
                productLabel = Json.string(rawLabel);
                if (!productLabel.isEmpty()) {
                    productLabel = label(productLabel);
                    if (!labelsSeen.add(productLabel)) throw new IllegalArgumentException("礼包标签重复");
                }
            }
            long open = time(Json.text(row, "openAt"), false), close = time(Json.text(row, "closeAt"), false);
            if (Json.num(row, "accountCloseAt") > 0) { open = Json.num(row, "accountOpenAt"); close = Json.num(row, "accountCloseAt"); }
            if (open > 0 && close > 0 && close < open) throw new IllegalArgumentException("礼包窗口无效");
            boolean isActive = active.contains(id);
            boolean soldOut = limit > 0 && bought >= limit;
            if (isActive || soldOut) wire.append("\nb\t").append(id).append('\t').append(isActive ? 1 : 0).append('\t').append(soldOut ? 1 : 0).append('\t').append(open).append('\t').append(close).append('\t').append(limit).append('\t').append(bought).append('\t').append(productLabel);
        }
        if (!seen.containsAll(active)) throw new IllegalArgumentException("礼包开放集合缺少对应条目");
    }
    private static void addRelease(Map<String, String> releases, String release, String owner) {
        if (release.isEmpty() || release.equals("release.default")) return;
        release = label(release);
        String prior = releases.put(release, owner);
        if (prior != null && !prior.equals(owner)) throw new IllegalArgumentException("活动排期标签归属冲突");
    }
    private static void events(Map<String, Object> root, StringBuilder wire) {
        Set<String> seen = new HashSet<>(); Map<String, String> releases = new LinkedHashMap<>();
        for (Object value : rows(root, "events", 4096)) {
            Map<String, Object> row = Json.object(value); String kind = Json.text(row, "kind");
            if (kind.equals("exchange") || row.get("override") == null) continue;
            Map<String, Object> override = Json.object(row.get("override"));
            if (Json.text(override, "mode").equals("auto")) continue;
            String key = label(row.get("label"));
            if (!seen.add(key)) throw new IllegalArgumentException("活动重复");
            String policy = rule(override, false);
            long priority = Json.num(row, "priority");
            if (priority < 0 || priority > Integer.MAX_VALUE) throw new IllegalArgumentException("活动优先级无效");
            wire.append("\ne\t").append(key).append('\t').append(policy).append('\t').append(priority).append('\t').append(label(kind));
            addRelease(releases, Json.text(row, "releaseLabel"), key);
            Object extras = row.get("extraReleaseLabels");
            if (extras != null) for (Object extra : Json.array(extras)) addRelease(releases, Json.string(extra), key);
            String suffix = key.replaceFirst("^.*?([0-9]+)$", "$1");
            if (suffix.matches("[0-9]{1,9}")) {
                int number = Integer.parseInt(suffix);
                if (kind.equals("score")) addRelease(releases, "release.scoreattack_" + number, key);
                if (kind.equals("wave")) for (String tail : new String[]{"", "_ranking", "_result"}) addRelease(releases, String.format(java.util.Locale.ROOT, "release.waveBattle_%02d%s", number, tail), key);
                if (kind.equals("dimension")) addRelease(releases, String.format(java.util.Locale.ROOT, "release.dimension_%02d", number), key);
            }
            if (kind.equals("hardmodeex")) addRelease(releases, "release." + key, key);
        }
        for (Map.Entry<String, String> entry : releases.entrySet()) wire.append("\nr\t").append(entry.getKey()).append('\t').append(entry.getValue());
    }
    private static void exchanges(Map<String, Object> root, StringBuilder wire) {
        if (Json.num(root, "schemaVersion") != 1 || Json.num(root, "nowUnix") <= 0) throw new IllegalArgumentException("交换所接口格式不匹配");
        Set<String> seen = new HashSet<>();
        for (Object value : rows(root, "shops", 4096)) {
            Map<String, Object> row = Json.object(value); String key = label(row.get("label"));
            if (!seen.add(key)) throw new IllegalArgumentException("交换所重复");
            Map<String, Object> official = Json.object(row.get("officialWindow"));
            long open = Json.num(official, "openUnix"), close = Json.num(official, "closeUnix");
            if (open < 0 || close < 0 || (open > 0 && close > 0 && close < open)) throw new IllegalArgumentException("交换所原生窗口无效");
            String policy = "4\t" + open + "\t" + close;
            if (row.get("override") != null) policy = rule(Json.object(row.get("override")), false);
            String kind = label(row.get("kind"));
            if (!kind.equals("regular") && !kind.equals("limited") && !kind.equals("lottery")) throw new IllegalArgumentException("交换所类别无效");
            if (kind.equals("regular")) {
                long uiType = Json.num(row, "uiType");
                if (uiType == 3) kind = "season";
                else if (uiType < 3) kind = "catalogue";
            }
            int automatic = Json.flag(official, "found") && Json.flag(row, "officialOpen") ? 1 : 0;
            wire.append("\nx\t").append(key).append('\t').append(policy).append('\t').append(automatic).append('\t').append(kind);
            String alias = Json.text(row, "limitedLabel");
            if (!alias.isEmpty()) {
                alias = label(alias);
                if (!seen.add(alias)) throw new IllegalArgumentException("限时交换所标识冲突");
                wire.append("\nx\t").append(alias).append('\t').append(policy).append('\t').append(automatic).append("\tlimited");
            }
            Set<String> items = new HashSet<>();
            for (Object item : rows(row, "itemLabels", 16384)) { String itemLabel = label(item); if (!items.add(itemLabel)) throw new IllegalArgumentException("交换所商品归属重复"); wire.append("\ni\t").append(itemLabel).append('\t').append(key); }
        }
        Set<String> releases = new HashSet<>();
        for (Object value : rows(root, "releaseOverrides", 16384)) {
            Map<String, Object> row = Json.object(value); String key = label(row.get("label"));
            if (key.equals("release.default") || !releases.add(key)) throw new IllegalArgumentException("交换所排期标签冲突");
            wire.append("\nz\t").append(key).append('\t').append(rule(Json.object(row.get("override")), false));
        }
    }
}
