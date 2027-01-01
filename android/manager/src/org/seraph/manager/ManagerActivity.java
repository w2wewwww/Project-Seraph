package org.seraph.manager;

import android.app.Activity;
import android.os.Build;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.ClipData;
import android.content.ClipDescription;
import android.content.ClipboardManager;
import android.os.PersistableBundle;
import android.graphics.Color;
import android.net.Uri;
import android.os.Bundle;
import android.os.Handler;
import android.view.ViewGroup;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.io.BufferedReader;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.net.HttpURLConnection;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.io.File;
import java.io.FileInputStream;
import org.json.JSONObject;

/** Phone-local service switchboard with an explicit clone client/resource update entry. */
public final class ManagerActivity extends Activity {
    private static final String PREFS = "seraph_manager";
    private static final String DEFAULT_GAME = "http://127.0.0.1:18443";
    private static final String DEFAULT_ADMIN = "http://127.0.0.1:18767";
    private EditText gameOrigin, adminOrigin;
    private CheckBox officialCdn;
    private TextView status;
    private SharedPreferences preferences;
    private final Handler handler = new Handler();
    private String pendingCommandId = "";
    private long pendingDeadline;
    private boolean destroyed;
    private long uiGeneration;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        preferences = getSharedPreferences(PREFS, MODE_PRIVATE);
        gameOrigin = field("健康检查：Lilypad 地址（游戏包固定为 127.0.0.1:18443）", preferences.getString("game", DEFAULT_GAME));
        adminOrigin = field("健康检查：管理 / SDK 地址（游戏包固定为 127.0.0.1:18767）", preferences.getString("admin", DEFAULT_ADMIN));
        officialCdn = new CheckBox(this);
        officialCdn.setText("官方资源 CDN 按需下载");
        officialCdn.setChecked(true);
        officialCdn.setEnabled(false);
        officialCdn.setTextColor(Color.DKGRAY);
        status = new TextView(this);
        status.setTextColor(Color.DKGRAY);
        status.setPadding(0, 18, 0, 18);
        LinearLayout root = new LinearLayout(this);
        root.setOrientation(LinearLayout.VERTICAL);
        root.setPadding(36, 32, 36, 32);
        TextView title = new TextView(this);
        title.setText("Seraph 本地服务管理"); title.setTextSize(22); title.setTextColor(Color.rgb(30, 45, 65));
        root.addView(title, params());
        TextView hint = new TextView(this);
        hint.setText("安卓版共存客户端 · 本地 Lilypad / SDK 网关 · 官方 CDN 按需下载"); hint.setTextColor(Color.GRAY);
        root.addView(hint, params());
        root.addView(gameOrigin, params()); root.addView(adminOrigin, params()); root.addView(officialCdn, params());
        Button save = button("保存配置"); save.setOnClickListener(v -> saveConfig()); root.addView(save, params());
        Button check = button("检查本地服务"); check.setOnClickListener(v -> checkServices()); root.addView(check, params());
        Button start = button("启动手机本地服务（管理器原生）"); start.setOnClickListener(v -> nativeService(true)); root.addView(start, params());
        Button stop = button("停止手机本地服务（管理器原生）"); stop.setOnClickListener(v -> nativeService(false)); root.addView(stop, params());
        Button admin = button("打开本地管理后台"); admin.setOnClickListener(v -> openAdmin()); root.addView(admin, params());
        Button saveAdmin = button("打开手机存档后台"); saveAdmin.setOnClickListener(v -> openSaveAdmin()); root.addView(saveAdmin, params());
        Button copyToken = button("复制管理令牌"); copyToken.setOnClickListener(v -> copyAdminToken()); root.addView(copyToken, params());
        Button launch = button("切换到本地化游戏"); launch.setOnClickListener(v -> launchGame()); root.addView(launch, params());
        Button updates = button("客户端与资源更新"); updates.setOnClickListener(v -> startActivity(new Intent(this, UpdateActivity.class))); root.addView(updates, params());
        Button clock = button("读取服务器时间"); clock.setOnClickListener(v -> readClock()); root.addView(clock, params());
        root.addView(status, params());
        ScrollView scroll = new ScrollView(this); scroll.addView(root); setContentView(scroll);
        if (state != null) {
            pendingCommandId = state.getString("pendingCommandId", "");
            pendingDeadline = state.getLong("pendingDeadline", 0L);
        }
        if (pendingCommandId.isEmpty()) checkServices();
        else handler.post(commandPoll);
    }

    private LinearLayout.LayoutParams params() { return new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT); }
    private EditText field(String label, String value) { EditText e = new EditText(this); e.setHint(label); e.setText(value); e.setSingleLine(true); return e; }
    private Button button(String text) { Button b = new Button(this); b.setText(text); return b; }
    private String normalize(String input, String fallback) { String v = input == null ? "" : input.trim(); while (v.endsWith("/")) v = v.substring(0, v.length() - 1); return v.isEmpty() ? fallback : v; }

    private void saveConfig() {
        String game = normalize(gameOrigin.getText().toString(), DEFAULT_GAME);
        String admin = normalize(adminOrigin.getText().toString(), DEFAULT_ADMIN);
        gameOrigin.setText(game); adminOrigin.setText(admin);
        preferences.edit().putString("game", game).putString("admin", admin).putBoolean("officialCdn", true).apply();
        status.setText("已保存管理器检查配置：Lilypad " + game + "，管理/SDK " + admin +
                "\n原生服务：管理器私有目录；不依赖 Termux / RUN_COMMAND；官方 CDN 直连");
    }

    private void checkServices() {
        if (!pendingCommandId.isEmpty()) return;
        saveConfig();
        final long generation = ++uiGeneration;
        final String game = gameOrigin.getText().toString(), admin = adminOrigin.getText().toString();
        new Thread(() -> {
            String ready = get(game + "/readyz"), health = get(admin + "/api/health");
            String clock = get(admin + "/api/client/server-clock");
            boolean healthy = ready.startsWith("200 ") && healthyAdmin(health);
            String state = healthy ? "服务正在运行（实时检查通过）"
                    : ready.startsWith("连接失败") && health.startsWith("连接失败")
                    ? "业务服务未连接；此检查不代替进程退出确认" : "服务未就绪或只有部分组件运行";
            runOnUiThread(() -> { if (!destroyed && generation == uiGeneration && pendingCommandId.isEmpty())
                status.setText(state + "\nLilypad: " + ready + "\nhealth: " + health + "\nclock: " + clock); });
        }, "SeraphManagerHealth").start();
    }
    private static boolean healthyAdmin(String response) {
        if (!response.startsWith("200 ")) return false;
        try { JSONObject value = new JSONObject(response.substring(4));
            return value.optBoolean("ok") && value.optBoolean("bridgeReady") && value.optBoolean("lilypadReady");
        } catch (Exception error) { return false; }
    }
    private void readClock() {
        if (!pendingCommandId.isEmpty()) return;
        final String endpoint = adminOrigin.getText().toString() + "/api/client/server-clock";
        final long generation = ++uiGeneration;
        new Thread(() -> { String value = get(endpoint); runOnUiThread(() -> {
            if (!destroyed && generation == uiGeneration && pendingCommandId.isEmpty()) status.setText("服务器时间\n" + value);
        }); }, "SeraphManagerClock").start();
    }

    private void nativeService(boolean start) {
        saveConfig();
        ++uiGeneration;
        try {
            Intent intent = new Intent(this, NativeServerService.class);
            intent.setAction(start ? NativeServerService.ACTION_START : NativeServerService.ACTION_STOP);
            pendingCommandId = java.util.UUID.randomUUID().toString();
            intent.putExtra(NativeServerService.EXTRA_COMMAND_ID, pendingCommandId);
            // STOP may be queued behind the current bounded START. Its UI
            // deadline covers both that wait and the actual shutdown budget.
            pendingDeadline = android.os.SystemClock.elapsedRealtime() + (start ? 190000L : 300000L);
            // stopService() does not deliver intent actions and cannot reach a
            // boot-owned backend after this controller has been reclaimed.
            if (Build.VERSION.SDK_INT >= 26) startForegroundService(intent); else startService(intent);
            status.setText(start ? "正在启动并核验本地服务……" : "正在停止并确认本地进程退出……");
            handler.removeCallbacks(commandPoll);
            handler.postDelayed(commandPoll, 250L);
        } catch (Exception error) {
            pendingCommandId = ""; handler.removeCallbacks(commandPoll);
            status.setText("无法控制管理器原生服务：" + error.getMessage());
        }
    }

    private final Runnable commandPoll = new Runnable() {
        @Override public void run() {
            if (destroyed || pendingCommandId.isEmpty()) return;
            try {
                File file = new File(getFilesDir(), "seraph-server/run/manager-status.json");
                if (file.isFile() && file.length() <= 65536L) {
                    byte[] bytes = new byte[(int)file.length()];
                    FileInputStream input = new FileInputStream(file);
                    int count = 0;
                    try { while (count < bytes.length) { int n = input.read(bytes, count, bytes.length-count); if (n < 0) break; count += n; } }
                    finally { input.close(); }
                    JSONObject result = new JSONObject(new String(bytes, 0, count, StandardCharsets.UTF_8));
                    if (result.optInt("schemaVersion") == 2 && pendingCommandId.equals(result.optString("commandId"))) {
                        String state = result.optString("state");
                        if ("ready".equals(state) || "stopped".equals(state) || "failed".equals(state)
                                || "reboot-required".equals(state) || "interrupted".equals(state)) {
                            pendingCommandId = "";
                            String message = "ready".equals(state) ? "本地服务已启动，实际进程与健康检查通过。"
                                    : "stopped".equals(state) ? "本地服务已停止，已确认服务进程退出。"
                                    : "reboot-required".equals(state) ? "宿主已更新；需重启设备后再启动本地服务。"
                                    : "启停未确认成功，请检查实际服务状态。";
                            String error = result.optString("error");
                            status.setText(message + (error.isEmpty() ? "" : "\n" + error));
                            return;
                        }
                    }
                }
            } catch (Exception ignored) { /* Atomic file may not exist during the first launch. */ }
            if (android.os.SystemClock.elapsedRealtime() >= pendingDeadline) {
                pendingCommandId = ""; status.setText("未收到本次启停的确认结果，请检查实际服务状态。"); return;
            }
            handler.postDelayed(this, 350L);
        }
    };

    @Override protected void onDestroy() {
        destroyed = true; handler.removeCallbacks(commandPoll); super.onDestroy();
    }
    @Override protected void onSaveInstanceState(Bundle out) {
        out.putString("pendingCommandId", pendingCommandId);
        out.putLong("pendingDeadline", pendingDeadline);
        super.onSaveInstanceState(out);
    }

    private void openAdmin() {
        try { startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(adminOrigin.getText().toString() + "/"))); }
        catch (Exception error) { status.setText("无法打开管理后台：" + error.getMessage()); }
    }

    private void openSaveAdmin() {
        try { startActivity(new Intent(Intent.ACTION_VIEW, Uri.parse(adminOrigin.getText().toString() + "/save/"))); }
        catch (Exception error) { status.setText("无法打开存档后台：" + error.getMessage()); }
    }

    private void copyAdminToken() {
        try {
            File config = new File(getFilesDir(), "seraph-server/instance/lilypad/config.android-test.yaml");
            StringBuilder text = new StringBuilder();
            try (BufferedReader reader = new BufferedReader(new java.io.InputStreamReader(new FileInputStream(config), StandardCharsets.UTF_8))) {
                String line; while ((line = reader.readLine()) != null) text.append(line).append('\n');
            }
            java.util.regex.Matcher match = java.util.regex.Pattern.compile("(?m)^\\s*adminToken:\\s*\"([0-9a-fA-F]{64})\"\\s*$").matcher(text);
            if (!match.find()) throw new IllegalStateException("请先启动本地服务生成管理令牌");
            ClipData clip = ClipData.newPlainText("Seraph 管理令牌", match.group(1));
            if (Build.VERSION.SDK_INT >= 33) {
                PersistableBundle extras = new PersistableBundle();
                extras.putBoolean(ClipDescription.EXTRA_IS_SENSITIVE, true); clip.getDescription().setExtras(extras);
            }
            ((ClipboardManager)getSystemService(CLIPBOARD_SERVICE)).setPrimaryClip(clip);
            status.setText("已复制管理令牌，可粘贴到服务器后台或存档后台登录。");
        } catch (Exception error) { status.setText("无法复制管理令牌：" + error.getMessage()); }
    }

    private String get(String endpoint) {
        HttpURLConnection connection = null;
        try {
            connection = (HttpURLConnection) new URL(endpoint).openConnection();
            connection.setConnectTimeout(2500); connection.setReadTimeout(5000); connection.setInstanceFollowRedirects(false);
            int code = connection.getResponseCode(); InputStream input = code >= 400 ? connection.getErrorStream() : connection.getInputStream();
            if (input == null) return code + " (empty)";
            BufferedReader reader = new BufferedReader(new InputStreamReader(input, StandardCharsets.UTF_8)); StringBuilder body = new StringBuilder(); String line;
            while ((line = reader.readLine()) != null && body.length() < 4096) body.append(line);
            return code + " " + body;
        } catch (Exception error) { return "连接失败：" + error.getClass().getSimpleName() + " " + error.getMessage(); }
        finally { if (connection != null) connection.disconnect(); }
    }

    private void launchGame() {
        saveConfig();
        Intent intent = getPackageManager().getLaunchIntentForPackage("com.heavenburnsred.seraph");
        if (intent == null) { status.setText("尚未安装共存客户端，请在“客户端与资源更新”中导入完整签名更新包。"); return; }
        intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK);
        try { startActivity(intent); status.setText("已切换到本地化游戏。资源由官方 CDN 按需下载，本地服务接管业务请求。"); }
        catch (Exception error) { status.setText("启动游戏失败：" + error.getMessage()); }
    }
}
