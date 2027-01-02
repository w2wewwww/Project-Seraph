package org.seraph.shopfix;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.HashSet;
import java.util.Map;
import java.util.Set;

public final class ScopeParserTest {
    private static int checks;
    private static final String ORIGIN = "http://127.0.0.1:18443";
    private static final String CLOCK = "{\"ok\":true,\"schemaVersion\":1,\"mode\":\"realtime\",\"nowUnix\":1700000000,\"nowUnixMs\":1700000000000,\"realUnix\":1700000000,\"realUnixMs\":1700000000000,\"offsetSeconds\":0,\"revision\":1}";
    private static final ScopeParser.Sample SAMPLE = new ScopeParser.Sample(CLOCK, 100, 5);
    private static void check(boolean value) { checks++; if (!value) throw new AssertionError("check " + checks); }
    private static void reject(Runnable action) { boolean failed = false; try { action.run(); } catch (RuntimeException error) { failed = true; } check(failed); }
    private static String parse(int group, String json) { return ScopeParser.parse(group, ORIGIN, json, SAMPLE, 100); }
    private static void tests() {
        check(ScopeParser.origin(ORIGIN + "/").equals(ORIGIN)); check(ScopeParser.origin("http://[::1]:18443").equals("http://[::1]:18443"));
        for (String origin : new String[]{"https://official.example:443", "http://localhost:18443", "http://127.0.0.1.evil:18443", "http://user@127.0.0.1:18443", "http://127.0.0.1:18443/api", "http://127.0.0.1:18443?token=x", "http://127.0.0.1:18443#x", "http://127.0.0.1:0", "http://127.0.0.1"}) reject(() -> ScopeParser.origin(origin));
        check(ScopeParser.time("2024/02/29 00:00:00", true) - ScopeParser.time("2024-02-29 00:00:00", false) == 32400);
        check(ScopeParser.time("", false) == 0);
        for (String time : new String[]{"2023-02-29 00:00:00", "2024-02-30 00:00:00", "2024-01-01 24:00:00", "2024-01-01 00:00:00Z", "2024-01-01 00:00:00 "}) reject(() -> ScopeParser.time(time, false));
        check(Json.num(Json.parse("{\"value\":9223372036854775807}"), "value") == Long.MAX_VALUE);
        check(Json.text(Json.parse("{\"value\":\"\\uD83D\\uDE00\"}"), "value").length() == 2);
        for (String bad : new String[]{"{\"a\":1,\"a\":2}", "{\"a\":{\"x\":null,\"x\":3}}", "{\"a\":01}", "{\"a\":1.}", "{\"a\":1e}", "{\"a\":\"\\uD800\"}", "{\"a\":\"x\n\"}", "{}x", "[]", "{\"a\":true,}"}) reject(() -> Json.parse(bad));
        reject(() -> Json.number(Json.parse("{\"a\":1.25}").get("a")));
        reject(() -> Json.number(Json.parse("{\"a\":9223372036854775808}").get("a")));
        String pool = parse(ScopeParser.POOLS, "{\"ok\":true,\"shops\":[{\"id\":11,\"status\":\"open\",\"override\":\"\",\"releaseLabel\":\"release.pool11\"},{\"id\":12,\"status\":\"ended\",\"override\":\"\"},{\"id\":13,\"status\":\"ended\",\"override\":\"closed\"}]}");
        check(pool.contains("\np\t11\t1\t4\t0\t0\t1\trelease.pool11")); check(!pool.contains("\np\t12\t")); check(pool.contains("\np\t13\t0\t2\t0\t0"));
        reject(() -> parse(ScopeParser.POOLS, "{\"ok\":true,\"shops\":[{\"id\":1},{\"id\":1}]}"));
        reject(() -> parse(ScopeParser.POOLS, "{\"ok\":true,\"shops\":[{\"id\":1,\"override\":\"bad\"}]}"));
        String pack = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":1,\"purchased\":1,\"accountOpenAt\":1700000000,\"accountCloseAt\":1700604800}]}");
        check(pack.contains("\nb\t11\t1\t1\t1700000000\t1700604800\t1\t1\t"));
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"12\"],\"packs\":[{\"productId\":\"11\"}]}"));
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\",\"11\"],\"packs\":[]}"));
        // 9-column pack with productLabel, limitedCount=3, purchased=0 → soldout=0, remaining=3
        String pack9 = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":0,\"productLabel\":\"com.heavenburnsred.testpack\",\"accountOpenAt\":1700000000,\"accountCloseAt\":1700604800}]}");
        check(pack9.contains("\nb\t11\t1\t0\t1700000000\t1700604800\t3\t0\tcom.heavenburnsred.testpack"));
        // purchased=1 → remaining=2, soldout still 0
        String pack9b = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":1,\"productLabel\":\"com.heavenburnsred.testpack\"}]}");
        check(pack9b.contains("\nb\t11\t1\t0\t0\t0\t3\t1\tcom.heavenburnsred.testpack"));
        // purchased=2 → remaining=1
        String pack9c = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":2,\"productLabel\":\"com.heavenburnsred.testpack\"}]}");
        check(pack9c.contains("\nb\t11\t1\t0\t0\t0\t3\t2\tcom.heavenburnsred.testpack"));
        // purchased=3 → remaining=0, soldout=1
        String pack9d = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":3,\"productLabel\":\"com.heavenburnsred.testpack\"}]}");
        check(pack9d.contains("\nb\t11\t1\t1\t0\t0\t3\t3\tcom.heavenburnsred.testpack"));
        // purchased > limit → soldout=1, remaining=0
        String pack9e = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":5,\"productLabel\":\"com.heavenburnsred.testpack\"}]}");
        check(pack9e.contains("\nb\t11\t1\t1\t0\t0\t3\t5\tcom.heavenburnsred.testpack"));
        // limitedCount=0 (unlimited) → soldout=0, remaining=INT32_MAX (not encoded, native handles)
        String pack9f = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":0,\"purchased\":0,\"productLabel\":\"com.heavenburnsred.testpack\"}]}");
        check(pack9f.contains("\nb\t11\t1\t0\t0\t0\t0\t0\tcom.heavenburnsred.testpack"));
        // Reject negative limitedCount
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":-1,\"purchased\":0}]}"));
        // Reject negative purchased
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":3,\"purchased\":-1}]}"));
        // Reject duplicate productLabel
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\",\"12\"],\"packs\":[{\"productId\":\"11\",\"productLabel\":\"com.heavenburnsred.testpack\"},{\"productId\":\"12\",\"productLabel\":\"com.heavenburnsred.testpack\"}]}"));
        // Reject invalid label characters
        reject(() -> parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"productLabel\":\"bad label!\"}]}"));
        // Empty productLabel is allowed (backward compat)
        String packNoLabel = parse(ScopeParser.PACKS, "{\"ok\":true,\"active\":[\"11\"],\"packs\":[{\"productId\":\"11\",\"limitedCount\":2,\"purchased\":0}]}");
        check(packNoLabel.contains("\nb\t11\t1\t0\t0\t0\t2\t0\t"));
        String event = parse(ScopeParser.EVENTS, "{\"ok\":true,\"events\":[{\"kind\":\"side\",\"label\":\"Event1\",\"releaseLabel\":\"release.Event1\",\"override\":{\"mode\":\"open\"}},{\"kind\":\"exchange\",\"label\":\"Shop1\",\"override\":{\"mode\":\"open\"}}]}");
        check(event.contains("\ne\tEvent1\t1\t0\t0")); check(event.contains("\nr\trelease.Event1\tEvent1")); check(!event.contains("Shop1"));
        reject(() -> parse(ScopeParser.EVENTS, "{\"ok\":true,\"events\":[{\"kind\":\"side\",\"label\":\"Event1\",\"releaseLabel\":\"release.same\",\"override\":{\"mode\":\"open\"}},{\"kind\":\"side\",\"label\":\"Event2\",\"releaseLabel\":\"release.same\",\"override\":{\"mode\":\"closed\"}}]}"));
        String exchange = "{\"ok\":true,\"schemaVersion\":1,\"nowUnix\":1700000000,\"shops\":[{\"label\":\"Shop1\",\"kind\":\"regular\",\"uiType\":3,\"limitedLabel\":\"Limited1\",\"officialWindow\":{\"found\":true,\"openUnix\":0,\"closeUnix\":0},\"officialOpen\":true,\"itemLabels\":[\"Item1\"],\"override\":{\"mode\":\"closed\"}}],\"releaseOverrides\":[]}";
        String exchanges = parse(ScopeParser.EXCHANGES, exchange);
        check(exchanges.contains("\nx\tShop1\t2\t0\t0\t1\tseason")); check(exchanges.contains("\nx\tLimited1\t2\t0\t0\t1\tlimited")); check(exchanges.contains("\ni\tItem1\tShop1"));
        check(parse(ScopeParser.EXCHANGES, exchange.replace("\"uiType\":3", "\"uiType\":4")).contains("\nx\tShop1\t2\t0\t0\t1\tregular"));
        check(parse(ScopeParser.EXCHANGES, exchange.replace("\"uiType\":3", "\"uiType\":2")).contains("\nx\tShop1\t2\t0\t0\t1\tcatalogue"));
        check(parse(ScopeParser.EXCHANGES, exchange.replace("\"kind\":\"regular\"", "\"kind\":\"limited\"")).contains("\nx\tShop1\t2\t0\t0\t1\tlimited"));
        reject(() -> parse(ScopeParser.EXCHANGES, exchange.replace("[\"Item1\"]", "[\"Item1\",\"Item1\"]")));
        reject(() -> new ScopeParser.Sample(CLOCK.replace("\"offsetSeconds\":0", "\"offsetSeconds\":60"), 100, 0));
        reject(() -> SAMPLE.header(0, ORIGIN, 99)); reject(() -> SAMPLE.header(0, ORIGIN, 15101));
        check(SAMPLE.header(0, ORIGIN, 1100).contains("\t1700000001000\t1700000001000\t"));
    }
    private static void actual(Path input, Path output) throws Exception {
        String clock = new String(Files.readAllBytes(input.resolve("server-clock.json")), StandardCharsets.UTF_8);
        ScopeParser.Sample sample = new ScopeParser.Sample(clock, 0, 0); Files.createDirectories(output);
        for (int group = 0; group < 5; group++) {
            String json = new String(Files.readAllBytes(input.resolve(ScopeParser.PATHS[group] + ".json")), StandardCharsets.UTF_8);
            String wire = ScopeParser.parse(group, ORIGIN, json, sample, 0); Files.write(output.resolve("wire" + group + ".txt"), wire.getBytes(StandardCharsets.US_ASCII));
            if (group == ScopeParser.POOLS) {
                Map<String, Object> root = Json.parse(json); Set<Long> expected = new HashSet<>(), seen = new HashSet<>();
                for (Object id : Json.array(root.get("effective"))) expected.add(Json.number(id));
                for (String line : wire.split("\n")) if (line.startsWith("p\t")) seen.add(Long.parseLong(line.split("\t")[1]));
                check(expected.equals(seen));
            }
            System.out.println("actual group=" + group + " wireBytes=" + wire.length() + " rows=" + (wire.split("\n").length - 1));
        }
    }
    public static void main(String[] args) throws Exception { tests(); if (args.length == 2) actual(Paths.get(args[0]), Paths.get(args[1])); System.out.println("java parser checks: " + checks + " passed"); }
}
