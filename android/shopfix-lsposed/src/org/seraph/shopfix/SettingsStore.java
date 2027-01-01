package org.seraph.shopfix;

import android.content.Context;
import android.content.SharedPreferences;

final class SettingsStore {
    static final String TARGET = "com.heavenburnsred.seraph";
    static final String PREFERENCES = "seraph_shopfix";
    static final class Settings {
        final String origin, token;
        final boolean enabled;
        private final boolean[] groups;
        Settings(String origin, String token, boolean enabled, boolean[] groups) {
            this.origin = ScopeParser.origin(origin);
            if (token == null || (!token.isEmpty() && (token.length() < 16 || token.length() > 1024 || !token.matches("[!-~]+")))) throw new IllegalArgumentException("管理凭据格式无效");
            if (groups == null || groups.length != 5) throw new IllegalArgumentException("功能分组无效");
            this.token = token; this.enabled = enabled; this.groups = groups.clone();
        }
        boolean group(int index) { return groups[index]; }
        String wire() {
            StringBuilder result = new StringBuilder("C1\t").append(origin).append('\t').append(enabled ? 1 : 0);
            for (boolean value : groups) result.append('\t').append(value ? 1 : 0);
            return result.toString();
        }
    }
    private static SettingsStore instance;
    private final SharedPreferences preferences;
    private volatile Settings current;
    private SettingsStore(Context context) {
        if (!TARGET.equals(context.getPackageName())) throw new IllegalArgumentException("只支持共存客户端");
        preferences = context.getSharedPreferences(PREFERENCES, Context.MODE_PRIVATE);
        boolean[] groups = new boolean[5];
        for (int i = 0; i < groups.length; i++) groups[i] = preferences.getBoolean("group" + i, true);
        current = new Settings(preferences.getString("origin", "http://127.0.0.1:18443"), preferences.getString("adminToken", ""), preferences.getBoolean("enabled", true), groups);
        if (!NativeController.configure(current.wire())) throw new IllegalStateException("运行时拒绝已保存设置");
    }
    static synchronized SettingsStore get(Context context) {
        if (instance == null) { Context application = context.getApplicationContext(); instance = new SettingsStore(application == null ? context : application); }
        return instance;
    }
    Settings read() { return current; }
    synchronized void save(Settings next) {
        Settings old = current;
        if (!NativeController.configure(next.wire())) throw new IllegalArgumentException("运行时拒绝设置");
        SharedPreferences.Editor editor = preferences.edit().putString("origin", next.origin).putString("adminToken", next.token).putBoolean("enabled", next.enabled);
        for (int i = 0; i < 5; i++) editor.putBoolean("group" + i, next.group(i));
        if (!editor.commit()) { NativeController.configure(old.wire()); throw new IllegalStateException("保存失败，已恢复原设置"); }
        current = next;
    }
}
