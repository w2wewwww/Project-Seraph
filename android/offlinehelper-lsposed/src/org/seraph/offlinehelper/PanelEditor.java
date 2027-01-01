package org.seraph.offlinehelper;

import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Unsaved input stays separate from active settings, including when changing teams. */
final class PanelEditor {
    static final String[] ATTRIBUTES = {"DP", "HP", "力量", "灵巧", "体力", "精神", "智力", "幸运"};
    static final class RowDraft {
        long id;
        boolean enabled;
        final String[] values = {"", "", "", "", "", "", "", ""};
    }
    private final Map<Integer, RowDraft[]> drafts = new HashMap<>();
    private final Map<Long, String> styleNames = new HashMap<>();
    private final Map<Integer, String> deckNames = new LinkedHashMap<>();
    String power, endurance;
    boolean visible;
    boolean dirty;
    int selectedDeck;
    long pendingCapture;

    PanelEditor(ConfigModel initial, int selected) {
        selectedDeck = ConfigModel.validDeck(selected) ? selected : 0;
        for (int deck = 0; deck < 24; deck++) deckNames.put(deck, deckLabel(deck));
        for (ConfigModel.Row row : initial.rows) deckNames.put(row.deck, deckLabel(row.deck));
        deckNames.put(selectedDeck, deckLabel(selectedDeck));
        power = Integer.toString(initial.power);
        endurance = Integer.toString(initial.endurance);
    }

    static String deckLabel(int deck) {
        if (deck == -10) return "异时层中央";
        if (deck >= -18 && deck <= -11) return "异时层卫星 " + (-deck - 10);
        if (deck >= -34 && deck <= -30) return "交替队伍 " + (-deck - 29);
        if (deck >= -38 && deck <= -35) return "连续战斗队伍 " + (-deck - 34);
        if (deck == -19) return "变量挑战";
        return deck >= 0 ? "编组 " + ((long) deck + 1) : "队伍 " + deck;
    }

    boolean updateDecks(Map<Integer, String> observed, ConfigModel saved) {
        if (observed.isEmpty()) return false;
        Map<Integer, String> next = new LinkedHashMap<>();
        for (Map.Entry<Integer, String> entry : observed.entrySet()) {
            if (!ConfigModel.validDeck(entry.getKey())) throw new IllegalArgumentException("读取的队伍编号无效");
            next.put(entry.getKey(), entry.getValue());
        }
        for (ConfigModel.Row row : saved.rows) next.putIfAbsent(row.deck, deckLabel(row.deck));
        for (int deck : new java.util.TreeSet<>(drafts.keySet())) next.putIfAbsent(deck, deckLabel(deck));
        next.putIfAbsent(selectedDeck, deckLabel(selectedDeck));
        boolean changed = !new ArrayList<>(next.keySet()).equals(new ArrayList<>(deckNames.keySet())) || !next.equals(deckNames);
        deckNames.clear(); deckNames.putAll(next);
        return changed;
    }

    int stepDeck(int direction) {
        List<Integer> decks = new ArrayList<>(deckNames.keySet());
        int position = decks.indexOf(selectedDeck);
        return decks.get((Math.max(0, position) + direction + decks.size()) % decks.size());
    }

    String deckDescription() {
        List<Integer> decks = new ArrayList<>(deckNames.keySet());
        return "编辑：" + deckNames.getOrDefault(selectedDeck, deckLabel(selectedDeck))
            + "（" + (decks.indexOf(selectedDeck) + 1) + " / " + decks.size() + "）";
    }

    boolean updateNames(Map<Long, String> observed) {
        boolean changed = false;
        for (Map.Entry<Long, String> entry : observed.entrySet()) {
            String name = entry.getValue();
            if (entry.getKey() <= 0 || name == null || name.isEmpty() || name.length() > 512) continue;
            if (!name.equals(styleNames.put(entry.getKey(), name))) changed = true;
        }
        return changed;
    }

    String rowLabel(ConfigModel saved, int position) {
        RowDraft row = rows(saved, selectedDeck)[position];
        return (position + 1) + ". " + (row.id == 0 ? "空位置" : styleNames.getOrDefault(row.id, "风格 " + row.id));
    }

    RowDraft[] rows(ConfigModel saved, int deck) {
        RowDraft[] result = drafts.get(deck);
        if (result == null) {
            result = fromRows(saved.rows, deck);
            drafts.put(deck, result);
        }
        return result;
    }

    void reloadIfClean(ConfigModel saved) {
        if (dirty || pendingCapture != 0) return;
        drafts.clear();
        power = Integer.toString(saved.power);
        endurance = Integer.toString(saved.endurance);
    }

    void importCaptures(List<ConfigModel> captures) {
        Map<Integer, RowDraft[]> incoming = new HashMap<>();
        for (ConfigModel capture : captures) {
            capture.validate();
            if (capture.rows.isEmpty()) throw new IllegalArgumentException("此队伍没有已读取的角色");
            int deck = capture.rows.get(0).deck;
            for (ConfigModel.Row row : capture.rows)
                if (row.deck != deck || row.id == 0) throw new IllegalArgumentException("读取的队伍成员无效");
            if (incoming.containsKey(deck)) throw new IllegalArgumentException("读取的队伍重复");
            RowDraft[] values = fromRows(capture.rows, deck);
            for (RowDraft row : values) row.enabled = false;
            incoming.put(deck, values);
        }
        drafts.putAll(incoming);
        dirty = true;
    }

    ConfigModel attributes(ConfigModel saved, int deck) {
        List<ConfigModel.Row> replacement = new ArrayList<>();
        RowDraft[] editing = rows(saved, deck);
        for (int position = 0; position < editing.length; position++) {
            RowDraft draft = editing[position];
            if (draft.id == 0) continue;
            ConfigModel.Row row = new ConfigModel.Row();
            row.deck = deck; row.position = position; row.id = draft.id; row.enabled = draft.enabled;
            for (int column = 0; column < 8; column++) {
                try { row.values[column] = value(draft.values[column], column < 2 ? 1 : 0, column < 2 ? 10000000 : 1000000); }
                catch (IllegalArgumentException error) {
                    throw new IllegalArgumentException("第 " + (position + 1) + " 人的 " + ATTRIBUTES[column] + " 无效；本次未应用属性");
                }
            }
            replacement.add(row);
        }
        if (replacement.isEmpty()) throw new IllegalArgumentException("请先读取所选队伍原值，再编辑和应用");
        ConfigModel candidate = ConfigModel.decode(saved.encode());
        candidate.rows.removeIf(row -> row.deck == deck);
        candidate.rows.addAll(replacement);
        candidate.stats = candidate.rows.stream().anyMatch(row -> row.enabled);
        candidate.validate();
        return candidate;
    }

    ConfigModel arcade(ConfigModel saved) {
        ConfigModel candidate = ConfigModel.decode(saved.encode());
        try {
            candidate.power = value(power, 0, 1000000);
            candidate.endurance = value(endurance, 0, 1000000);
        } catch (IllegalArgumentException error) {
            throw new IllegalArgumentException("力气、耐久应为 0–1000000 的整数；本次未应用");
        }
        candidate.arcade = true;
        candidate.arcadeOverride = true;
        return candidate;
    }

    private static RowDraft[] fromRows(List<ConfigModel.Row> values, int deck) {
        RowDraft[] result = new RowDraft[6];
        for (int i = 0; i < result.length; i++) result[i] = new RowDraft();
        for (ConfigModel.Row row : values) {
            if (row.deck != deck) continue;
            RowDraft draft = result[row.position];
            draft.id = row.id; draft.enabled = row.enabled;
            if (row.id > 0) for (int i = 0; i < 8; i++) draft.values[i] = Integer.toString(row.values[i]);
        }
        return result;
    }

    private static int value(String text, int min, int max) {
        if (text == null || !text.matches("0|[1-9][0-9]{0,7}")) throw new IllegalArgumentException("数字格式无效");
        long parsed = Long.parseLong(text);
        if (parsed < min || parsed > max) throw new IllegalArgumentException("数字超出范围");
        return (int) parsed;
    }
}
