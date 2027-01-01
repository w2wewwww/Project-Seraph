package org.seraph.offlinehelper;

import java.util.Arrays;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.Map;

/** Storage failures and unsaved editor input, without Android views or game objects. */
public final class PanelWorkflowTest {
    private static int checks;
    private static void check(boolean value) { checks++; if (!value) throw new AssertionError("workflow check " + checks); }
    private static void rejected(Runnable action) {
        boolean rejected = false;
        try { action.run(); } catch (RuntimeException expected) { rejected = true; }
        check(rejected);
    }
    private static final class Storage implements ConfigRepository.Storage {
        String value;
        boolean failNext;
        int writes;
        @Override public String read() { return value; }
        @Override public boolean write(String next) {
            writes++; value = next; // SharedPreferences may update memory even when disk commit fails.
            if (failNext) { failNext = false; return false; }
            return true;
        }
    }
    private static final class Runtime implements ConfigRepository.Runtime {
        String active;
        boolean rejectNext;
        int calls;
        @Override public boolean configure(String value) {
            calls++;
            if (rejectNext) { rejectNext = false; active = new ConfigModel().encode(); return false; }
            active = ConfigModel.decode(value).encode(); return true;
        }
    }
    private static ConfigModel seed() {
        ConfigModel model = new ConfigModel();
        model.enabled = true; model.sp = 1; model.dungeon = true;
        model.arcade = model.arcadeOverride = true; model.power = 20000; model.endurance = 30000;
        for (int deck : new int[] {0, 5}) for (int position = 0; position < 2; position++) {
            ConfigModel.Row row = new ConfigModel.Row();
            row.deck = deck; row.position = position; row.id = position == 0 ? Long.MAX_VALUE : 1004307;
            row.enabled = position == 0;
            row.values[0] = 5254; row.values[1] = 1980;
            for (int c = 2; c < 8; c++) row.values[c] = 800 + c;
            model.rows.add(row);
        }
        return model;
    }
    private static ConfigModel.Row row(ConfigModel model, int deck, int position) {
        return model.rows.stream().filter(value -> value.deck == deck && value.position == position).findFirst().get();
    }

    public static void main(String[] args) {
        Storage storage = new Storage(); Runtime runtime = new Runtime();
        ConfigRepository repository = new ConfigRepository(storage, runtime);
        check(storage.value == null && !repository.ownsConfig() && !repository.snapshot().enabled);
        check(runtime.calls == 1);
        repository.migrate(null);
        check(storage.writes == 0 && !repository.ownsConfig());
        repository.migrate("invalid");
        check(storage.value == null && !repository.ownsConfig() && !repository.snapshot().enabled);
        ConfigModel old = seed();
        repository.migrate(old.preferenceValue());
        check(repository.ownsConfig() && storage.value.equals(old.preferenceValue()));
        check(runtime.active.equals(old.encode()));
        check(repository.snapshot().power == 20000 && repository.snapshot().endurance == 30000);
        check(repository.snapshot().rows.size() == 4 && row(repository.snapshot(), 5, 0).id == Long.MAX_VALUE);
        ConfigModel copy = repository.snapshot(); copy.rows.get(0).values[2] = 0;
        check(repository.snapshot().rows.get(0).values[2] == 802);
        ConfigModel next = repository.snapshot(); next.sp = 2;
        repository.save(next);
        int writes = storage.writes, calls = runtime.calls;
        repository.migrate(new ConfigModel().preferenceValue());
        check(storage.writes == writes && runtime.calls == calls && repository.snapshot().sp == 2);
        ConfigRepository reopened = new ConfigRepository(storage, new Runtime());
        check(reopened.snapshot().encode().equals(next.encode()));

        ConfigModel candidate = repository.snapshot(); candidate.power = 12345;
        String beforeStorage = storage.value, beforeRuntime = runtime.active, before = repository.snapshot().encode();
        long revision = repository.revision();
        calls = runtime.calls; storage.failNext = true;
        rejected(() -> repository.save(candidate));
        check(storage.value.equals(beforeStorage) && runtime.calls == calls && runtime.active.equals(beforeRuntime));
        check(repository.snapshot().encode().equals(before) && repository.revision() == revision);
        runtime.rejectNext = true;
        rejected(() -> repository.save(candidate));
        check(storage.value.equals(beforeStorage) && runtime.active.equals(beforeRuntime));
        check(repository.snapshot().encode().equals(before) && repository.revision() == revision);
        ConfigModel invalid = repository.snapshot(); invalid.rows.get(0).values[0] = 0;
        writes = storage.writes; calls = runtime.calls;
        rejected(() -> repository.save(invalid));
        check(storage.writes == writes && runtime.calls == calls && repository.snapshot().encode().equals(before));

        Storage badStorage = new Storage(); badStorage.value = "broken owned file";
        Runtime badRuntime = new Runtime();
        ConfigRepository bad = new ConfigRepository(badStorage, badRuntime);
        bad.migrate(old.preferenceValue());
        check(bad.ownsConfig() && badStorage.value.equals("broken owned file") && !bad.snapshot().enabled);
        check(badRuntime.active.equals(new ConfigModel().encode()));

        PanelEditor editor = new PanelEditor(repository.snapshot(), 0);
        check(editor.power.equals("20000") && editor.endurance.equals("30000"));
        PanelEditor.RowDraft[] first = editor.rows(repository.snapshot(), 0);
        check(first[0].id == Long.MAX_VALUE && first[0].enabled && first[2].id == 0);
        first[0].values[2] = "9999"; first[1].values[0] = "";
        editor.dirty = true;
        rejected(() -> editor.attributes(repository.snapshot(), 0));
        check(repository.snapshot().encode().equals(before));
        editor.rows(repository.snapshot(), 5)[0].values[2] = "1234";
        check(editor.rows(repository.snapshot(), 0)[0].values[2].equals("9999"));
        first[1].values[0] = "5254";
        ConfigModel applied = editor.attributes(repository.snapshot(), 0);
        check(row(applied, 0, 0).values[2] == 9999 && applied.stats);
        check(row(applied, 5, 0).values[2] == 802 && row(applied, 5, 0).id == Long.MAX_VALUE);
        check(applied.power == 20000 && applied.endurance == 30000 && applied.sp == 2 && applied.dungeon);
        check(row(repository.snapshot(), 0, 0).values[2] == 802);
        first[1].values[0] = "01";
        rejected(() -> editor.attributes(repository.snapshot(), 0));
        first[1].values[0] = "10000001";
        rejected(() -> editor.attributes(repository.snapshot(), 0));
        first[1].values[0] = "10000000";
        check(row(editor.attributes(repository.snapshot(), 0), 0, 1).values[0] == 10000000);

        ConfigModel capture = new ConfigModel();
        ConfigModel.Row captured = new ConfigModel.Row();
        captured.deck = 0; captured.position = 4; captured.id = Long.MAX_VALUE; captured.enabled = true;
        captured.values[0] = 100; captured.values[1] = 200;
        capture.rows.add(captured);
        editor.importCaptures(Collections.singletonList(capture));
        PanelEditor.RowDraft[] imported = editor.rows(repository.snapshot(), 0);
        check(imported[4].id == Long.MAX_VALUE && !imported[4].enabled && imported[0].id == 0);
        check(imported[4].values[0].equals("100") && row(repository.snapshot(), 0, 0).values[0] == 5254);
        imported[4].enabled = true;
        ConfigModel partial = editor.attributes(repository.snapshot(), 0);
        check(partial.rows.stream().filter(value -> value.deck == 0).count() == 1);
        check(row(partial, 0, 4).enabled && row(partial, 5, 0).values[2] == 802);
        ConfigModel mixed = ConfigModel.decode(capture.encode());
        ConfigModel.Row other = new ConfigModel.Row(); other.deck = 1; other.id = 1; other.values[0] = other.values[1] = 1;
        mixed.rows.add(other);
        rejected(() -> editor.importCaptures(Arrays.asList(seed(), mixed)));
        check(editor.rows(repository.snapshot(), 0)[4].id == Long.MAX_VALUE);
        check(editor.rows(repository.snapshot(), 5)[0].values[2].equals("1234"));

        editor.power = ""; editor.endurance = "30000";
        rejected(() -> editor.arcade(repository.snapshot()));
        check(repository.snapshot().encode().equals(before));
        ConfigModel disabled = repository.snapshot(); disabled.disableAll();
        repository.save(disabled);
        check(!repository.snapshot().enabled && !repository.snapshot().stats && repository.snapshot().sp == 0);
        check(repository.snapshot().rows.size() == 4 && repository.snapshot().power == 20000 && repository.snapshot().endurance == 30000);
        check(editor.power.equals("") && editor.rows(repository.snapshot(), 5)[0].values[2].equals("1234"));
        editor.power = "0"; editor.endurance = "1000000";
        ConfigModel arcade = editor.arcade(repository.snapshot());
        check(arcade.arcade && arcade.arcadeOverride && arcade.power == 0 && arcade.endurance == 1000000);
        check(!arcade.enabled && arcade.rows.size() == 4 && row(arcade, 5, 0).id == Long.MAX_VALUE);
        editor.power = "1000001"; rejected(() -> editor.arcade(repository.snapshot()));
        ConfigModel special = seed();
        ConfigModel captureSecond = new ConfigModel();
        ConfigModel.Row second = new ConfigModel.Row();
        second.deck = -11; second.position = 0; second.id = Long.MAX_VALUE;
        second.values[0] = 10000; second.values[1] = 8000;
        captureSecond.rows.add(second);
        ConfigModel.Row central = new ConfigModel.Row();
        central.deck = -10; central.position = 0; central.id = Long.MAX_VALUE; central.enabled = true;
        central.values[0] = 10000; central.values[1] = 8000; central.values[2] = 1111;
        special.rows.add(central);
        PanelEditor specialEditor = new PanelEditor(special, -10);
        specialEditor.importCaptures(Collections.singletonList(captureSecond));
        specialEditor.selectedDeck = -11;
        specialEditor.rows(special, -11)[0].enabled = true;
        specialEditor.rows(special, -11)[0].values[2] = "2222";
        Map<Integer, String> catalog = new LinkedHashMap<>();
        catalog.put(-10, PanelEditor.deckLabel(-10)); catalog.put(-11, PanelEditor.deckLabel(-11));
        check(specialEditor.updateDecks(catalog, special));
        check(specialEditor.deckDescription().contains("异时层卫星 1"));
        specialEditor.selectedDeck = -10; check(specialEditor.stepDeck(1) == -11);
        specialEditor.selectedDeck = -11;
        Map<Long, String> names = new LinkedHashMap<>();
        String fullName = "SS 茅森月歌 [黎明之梦与无尽星空] \ud83c\udf19";
        names.put(Long.MAX_VALUE, fullName);
        check(specialEditor.updateNames(names) && specialEditor.rowLabel(special, 0).equals("1. " + fullName));
        check(!specialEditor.updateNames(names));
        check(specialEditor.rows(special, -11)[0].enabled && specialEditor.rows(special, -11)[0].values[2].equals("2222"));
        ConfigModel specialApplied = specialEditor.attributes(special, -11);
        check(row(specialApplied, -11, 0).values[2] == 2222 && row(specialApplied, -10, 0).values[2] == 1111);
        check(row(specialApplied, 5, 0).values[2] == 802 && specialApplied.sp == special.sp);
        check(ConfigModel.fromPreferenceValue(specialApplied.preferenceValue()).encode().equals(specialApplied.encode()));
        check(PanelEditor.deckLabel(-30).equals("交替队伍 1") && PanelEditor.deckLabel(-38).equals("连续战斗队伍 4"));
        specialEditor.rows(special, -11)[0].values[0] = "";
        rejected(() -> specialEditor.attributes(special, -11));
        check(row(special, -10, 0).values[2] == 1111);
        System.out.println("panel workflow checks: " + checks + " passed (host, no Android UI or gameplay)");
    }
}
