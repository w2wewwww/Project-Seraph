package org.seraph.shopfix;

import java.math.BigDecimal;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Bounded JSON reader with duplicate-key rejection, shared with host tests. */
final class Json {
    private final String text;
    private int offset, nodes;
    private Json(String input) {
        if (input == null || input.length() > 4 * 1024 * 1024) throw new IllegalArgumentException("JSON size");
        text = input;
    }
    static Map<String, Object> parse(String input) {
        Json parser = new Json(input);
        Object result = parser.value(0);
        parser.space();
        if (parser.offset != input.length()) throw new IllegalArgumentException("JSON trailing data");
        return object(result);
    }
    private void space() { while (offset < text.length() && " \t\r\n".indexOf(text.charAt(offset)) >= 0) offset++; }
    private boolean take(char ch) { space(); if (offset < text.length() && text.charAt(offset) == ch) { offset++; return true; } return false; }
    private void need(char ch) { if (!take(ch)) throw new IllegalArgumentException("JSON punctuation"); }
    private Object value(int depth) {
        if (depth > 32 || ++nodes > 262144) throw new IllegalArgumentException("JSON complexity");
        space();
        if (offset >= text.length()) throw new IllegalArgumentException("JSON truncated");
        char ch = text.charAt(offset);
        if (ch == '{') {
            offset++;
            Map<String, Object> result = new LinkedHashMap<>();
            if (take('}')) return result;
            do {
                space(); String key = stringValue(); need(':');
                if (result.containsKey(key)) throw new IllegalArgumentException("JSON duplicate key");
                result.put(key, value(depth + 1));
            } while (take(','));
            need('}'); return result;
        }
        if (ch == '[') {
            offset++; List<Object> result = new ArrayList<>();
            if (take(']')) return result;
            do { result.add(value(depth + 1)); } while (take(','));
            need(']'); return result;
        }
        if (ch == '"') return stringValue();
        for (String word : new String[]{"true", "false", "null"}) {
            if (text.startsWith(word, offset)) { offset += word.length(); return word.equals("null") ? null : Boolean.valueOf(word); }
        }
        int begin = offset;
        if (ch == '-') offset++;
        if (offset >= text.length()) throw new IllegalArgumentException("JSON number");
        if (text.charAt(offset) == '0') offset++;
        else { int first = offset; digits(); if (first == offset) throw new IllegalArgumentException("JSON value"); }
        if (offset < text.length() && text.charAt(offset) == '.') { offset++; int first = offset; digits(); if (first == offset) throw new IllegalArgumentException("JSON fraction"); }
        if (offset < text.length() && (text.charAt(offset) == 'e' || text.charAt(offset) == 'E')) {
            offset++; if (offset < text.length() && (text.charAt(offset) == '+' || text.charAt(offset) == '-')) offset++;
            int first = offset; digits(); if (first == offset) throw new IllegalArgumentException("JSON exponent");
        }
        if (offset - begin > 64) throw new IllegalArgumentException("JSON numeric size");
        return new BigDecimal(text.substring(begin, offset));
    }
    private void digits() { while (offset < text.length() && text.charAt(offset) >= '0' && text.charAt(offset) <= '9') offset++; }
    private String stringValue() {
        if (offset >= text.length() || text.charAt(offset++) != '"') throw new IllegalArgumentException("JSON string");
        StringBuilder result = new StringBuilder();
        while (offset < text.length()) {
            char ch = text.charAt(offset++);
            if (ch == '"') {
                String value = result.toString();
                for (int i = 0; i < value.length(); i++) {
                    if (Character.isHighSurrogate(value.charAt(i))) {
                        if (++i >= value.length() || !Character.isLowSurrogate(value.charAt(i))) throw new IllegalArgumentException("JSON surrogate");
                    } else if (Character.isLowSurrogate(value.charAt(i))) throw new IllegalArgumentException("JSON surrogate");
                }
                return value;
            }
            if (ch < 32) throw new IllegalArgumentException("JSON control");
            if (ch == '\\') {
                if (offset >= text.length()) throw new IllegalArgumentException("JSON escape");
                char escape = text.charAt(offset++);
                switch (escape) {
                    case '"': case '\\': case '/': ch = escape; break;
                    case 'b': ch = '\b'; break;
                    case 'f': ch = '\f'; break;
                    case 'n': ch = '\n'; break;
                    case 'r': ch = '\r'; break;
                    case 't': ch = '\t'; break;
                    case 'u':
                        if (offset + 4 > text.length()) throw new IllegalArgumentException("JSON Unicode");
                        int code = 0;
                        for (int i = 0; i < 4; i++) { int part = Character.digit(text.charAt(offset++), 16); if (part < 0) throw new IllegalArgumentException("JSON Unicode"); code = code * 16 + part; }
                        ch = (char) code; break;
                    default: throw new IllegalArgumentException("JSON escape");
                }
            }
            result.append(ch);
            if (result.length() > 1024 * 1024) throw new IllegalArgumentException("JSON string size");
        }
        throw new IllegalArgumentException("JSON unterminated string");
    }
    @SuppressWarnings("unchecked") static Map<String, Object> object(Object value) {
        if (!(value instanceof Map)) throw new IllegalArgumentException("JSON object required");
        return (Map<String, Object>) value;
    }
    @SuppressWarnings("unchecked") static List<Object> array(Object value) {
        if (!(value instanceof List)) throw new IllegalArgumentException("JSON array required");
        return (List<Object>) value;
    }
    static String string(Object value) { if (!(value instanceof String)) throw new IllegalArgumentException("JSON string required"); return (String) value; }
    static long number(Object value) { if (!(value instanceof BigDecimal)) throw new IllegalArgumentException("JSON integer required"); return ((BigDecimal) value).longValueExact(); }
    static boolean bool(Object value) { if (!(value instanceof Boolean)) throw new IllegalArgumentException("JSON boolean required"); return (Boolean) value; }
    static String text(Map<String, Object> row, String key) { Object value = row.get(key); return value == null ? "" : string(value); }
    static long num(Map<String, Object> row, String key) { Object value = row.get(key); return value == null ? 0 : number(value); }
    static boolean flag(Map<String, Object> row, String key) { Object value = row.get(key); return value != null && bool(value); }
}
