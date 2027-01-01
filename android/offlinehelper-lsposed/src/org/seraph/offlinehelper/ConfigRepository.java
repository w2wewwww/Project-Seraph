package org.seraph.offlinehelper;

/** Commits a complete validated configuration before publishing it to the game runtime. */
final class ConfigRepository {
    interface Storage {
        String read();
        boolean write(String value); // null removes the owned value
    }
    interface Runtime {
        boolean configure(String value);
    }

    private final Storage storage;
    private final Runtime runtime;
    private ConfigModel current = new ConfigModel();
    private String published = "";
    private boolean owned;
    private long revision;
    private String status = "辅助默认关闭，可在游戏内设置";

    ConfigRepository(Storage storage, Runtime runtime) {
        this.storage = storage;
        this.runtime = runtime;
        String saved = storage.read();
        owned = saved != null;
        if (owned) {
            try {
                ConfigModel decoded = ConfigModel.fromPreferenceValue(saved);
                publish(decoded.encode());
                current = decoded;
                status = "已读取游戏内保存的设置";
            } catch (RuntimeException error) {
                publish(current.encode());
                status = "游戏内设置无效，辅助已关闭：" + error.getMessage();
            }
        } else publish(current.encode());
    }

    ConfigModel snapshot() { return ConfigModel.decode(current.encode()); }
    boolean ownsConfig() { return owned; }
    long revision() { return revision; }
    String status() { return status; }

    /** An unreadable legacy file is not replaced by a permanently saved default. */
    void migrate(String legacy) {
        if (owned || legacy == null) return;
        try {
            save(ConfigModel.fromPreferenceValue(legacy));
            status = "已迁移旧设置，后续直接在游戏内保存";
        } catch (RuntimeException error) {
            status = "旧设置未迁移，辅助保持关闭：" + error.getMessage();
        }
    }

    void save(ConfigModel candidate) {
        // Both encodings validate all rows before storage or runtime state changes.
        String serialized = candidate.encode();
        String envelope = candidate.preferenceValue();
        String previousStored = storage.read();
        String previousRuntime = current.encode();
        if (!storage.write(envelope)) {
            boolean restored = storage.write(previousStored);
            throw new IllegalStateException(restored ? "保存失败，当前设置未应用" : "保存失败，旧设置文件恢复失败");
        }
        try {
            if (!runtime.configure(serialized)) throw new IllegalArgumentException("原生设置校验失败");
        } catch (RuntimeException error) {
            boolean runtimeRestored = runtime.configure(previousRuntime);
            boolean storageRestored = storage.write(previousStored);
            if (!runtimeRestored || !storageRestored)
                throw new IllegalStateException("应用失败，旧设置恢复未完成", error);
            throw new IllegalStateException("应用失败，已恢复旧设置：" + error.getMessage(), error);
        }
        published = serialized;
        current = ConfigModel.decode(serialized);
        owned = true;
        revision++;
        status = "已保存在游戏内";
    }

    private void publish(String serialized) {
        if (serialized.equals(published)) return;
        if (!runtime.configure(serialized)) throw new IllegalArgumentException("原生设置校验失败");
        published = serialized;
        revision++;
    }
}
