package org.seraph.offlinehelper;

import android.content.Context;
import android.content.SharedPreferences;
import de.robv.android.xposed.XSharedPreferences;
import de.robv.android.xposed.XposedBridge;

/** Game-private storage; the module's old preferences are used only for migration. */
final class ConfigStore {
    static final String SETTINGS = "seraph_offlinehelper";
    static final String UI = "seraph_offlinehelper_ui";
    private static ConfigStore instance;
    private final ConfigRepository repository;
    private final SharedPreferences positions;
    private XSharedPreferences legacy;

    private ConfigStore(Context context) {
        Context game = context.getApplicationContext();
        if (game == null) game = context;
        if (!ConfigModel.TARGET.equals(game.getPackageName())) throw new IllegalArgumentException("配置作用域不匹配");
        final SharedPreferences settings = game.getSharedPreferences(SETTINGS, Context.MODE_PRIVATE);
        positions = game.getSharedPreferences(UI, Context.MODE_PRIVATE);
        repository = new ConfigRepository(new ConfigRepository.Storage() {
            @Override public String read() { return settings.getString(ConfigModel.KEY, null); }
            @Override public boolean write(String value) {
                SharedPreferences.Editor editor = settings.edit();
                if (value == null) editor.remove(ConfigModel.KEY); else editor.putString(ConfigModel.KEY, value);
                return editor.commit();
            }
        }, NativeController::configure);
        refreshLegacy();
    }

    static synchronized ConfigStore get(Context context) {
        if (instance == null) instance = new ConfigStore(context);
        return instance;
    }

    synchronized void refreshLegacy() {
        if (repository.ownsConfig()) { legacy = null; return; }
        try {
            if (legacy == null) legacy = new XSharedPreferences(ConfigModel.MODULE, ConfigModel.PREFS);
            legacy.reload();
            if (legacy.getFile() != null && legacy.getFile().canRead() && legacy.contains(ConfigModel.KEY))
                repository.migrate(legacy.getString(ConfigModel.KEY, null));
        } catch (RuntimeException error) {
            XposedBridge.log("SeraphOfflineHelper: legacy migration unavailable: " + error.getClass().getSimpleName());
        }
        ModuleEntry.preferenceStatus = repository.status();
    }

    synchronized ConfigModel snapshot() { return repository.snapshot(); }
    synchronized long revision() { return repository.revision(); }
    synchronized boolean needsMigration() { return !repository.ownsConfig(); }
    synchronized String status() { return repository.status(); }
    synchronized void save(ConfigModel model) {
        repository.save(model);
        legacy = null;
        ModuleEntry.preferenceStatus = repository.status();
    }

    int selectedDeck() { int deck = positions.getInt("deck", 0); return ConfigModel.validDeck(deck) ? deck : 0; }
    void selectDeck(int deck) { positions.edit().putInt("deck", deck).apply(); }
    float position(String key, float fallback) {
        float value = positions.getFloat(key, fallback);
        return Float.isNaN(value) || Float.isInfinite(value) ? fallback : Math.max(0f, Math.min(1f, value));
    }
    void position(String key, float x, float y) {
        positions.edit().putFloat(key + "_x", x).putFloat(key + "_y", y).apply();
    }
}
