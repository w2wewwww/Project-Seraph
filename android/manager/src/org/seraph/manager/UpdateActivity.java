package org.seraph.manager;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.net.Uri;
import android.os.Build;
import android.os.Bundle;
import android.os.Handler;
import android.provider.Settings;
import android.graphics.Color;
import android.graphics.Insets;
import android.view.ViewGroup;
import android.view.WindowInsets;
import android.view.WindowInsetsController;
import android.widget.Button;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.EditText;
import android.text.InputType;
import org.json.JSONObject;

/** A concrete review/import/install/resource/rollback entry in the manager. */
public final class UpdateActivity extends Activity {
    private static final int OPEN_BUNDLE = 813;
    private static final int OPEN_SIGNING_KEY = 814;
    private final Handler handler = new Handler();
    private TextView status;
    private boolean busy, destroyed;
    private String shownStatus = "", confirmationSession = "";
    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        if (state != null) confirmationSession = state.getString("confirmationSession", "");
        LinearLayout layout = new LinearLayout(this); layout.setOrientation(LinearLayout.VERTICAL); layout.setPadding(36, 32, 36, 32);
        TextView title = new TextView(this); title.setText("客户端与资源更新"); title.setTextSize(22); layout.addView(title, params());
        TextView hint = new TextView(this);
        hint.setText("官服完成更新后，点击“从官服同步共存客户端”，即可同步完整客户端及官服公开 catalog 中的最新 master，自动启动私服，等待健康检查并报告结果。无需额外更新服务器。首次使用需导入现有客户端签名身份，并已授权管理器使用 Root。\n同步前请正常退出共存游戏；官服的资源热更新也需先完成。账号、存档和缓存保留，资源从官方 CDN 按需补齐。客户端格式或原生接口发生变化时，需更新管理器的对应适配规则。");
        hint.setTextColor(Color.DKGRAY); layout.addView(hint, params());
        add(layout, "从官服同步共存客户端", () -> {
            LocalSyncService.enqueue(this); status.setText("已开始从本机官服同步，请在此页查看进度。");
        });
        add(layout, "检查已安装版本与适配状态", () -> run("正在检查版本、程序指纹与资源选择……", () -> new UpdateController(this).check()));
        add(layout,"仅同步官服 master 并启动私服",()->{LocalSyncService.enqueue(this,true);status.setText("已开始同步官服 master，完成后自动启动私服并检查健康状态。");});
        add(layout, "首次设置：导入现有客户端签名", () -> {
            Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*");
            try { startActivityForResult(intent, OPEN_SIGNING_KEY); } catch (Exception error) { status.setText("无法打开文件选择器：" + error.getMessage()); }
        });
        add(layout, "导入并验证更新包", () -> {
            if (busy) return; Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT).addCategory(Intent.CATEGORY_OPENABLE).setType("*/*");
            try { startActivityForResult(intent, OPEN_BUNDLE); } catch (Exception error) { status.setText("无法打开文件选择器：" + error.getMessage()); }
        });
        add(layout, "应用已验证更新", () -> run("正在重新验证并应用更新……", () -> {
            UpdateController controller = new UpdateController(this); String result = controller.apply();
            JSONObject pending = controller.pending(); if (pending != null && pending.optString("state").equals("finalizing")) UpdateFinalizeService.enqueue(this);
            return result;
        }));
        add(layout, "使用 Root 安装已验证客户端", () -> run("正在通过已授权 Root 提交完整客户端安装……", () -> {
            UpdateController controller = new UpdateController(this); String result = controller.applyRoot();
            JSONObject pending = controller.pending(); if (pending != null && pending.optString("state").equals("finalizing")) UpdateFinalizeService.enqueue(this);
            return result;
        }));
        add(layout, "继续完成上次更新", this::resume);
        add(layout, "回滚到上一资源目录", () -> run("正在校验上一资源目录并切换……", () -> new UpdateController(this).rollback()));
        add(layout, "允许管理器安装客户端", () -> {
            if (Build.VERSION.SDK_INT >= 26) startActivity(new Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, Uri.parse("package:" + getPackageName())));
            else status.setText("请在 Android 系统设置中允许安装此来源。");
        });
        add(layout, "取消等待中的客户端安装", () -> run("正在取消系统安装会话……", () -> new UpdateController(this).cancelInstall()));
        add(layout, "清理管理器本地更新包", () -> run("正在清理本地更新包……", () -> new UpdateController(this).clearPrepared()));
        status = new TextView(this); status.setTextColor(Color.DKGRAY); status.setTextIsSelectable(true); status.setPadding(0, 20, 0, 20); layout.addView(status, params());
        ScrollView scroll = new ScrollView(this); scroll.addView(layout); setContentView(scroll);
        fitSystemBars(scroll);
        run("正在读取当前更新状态……", () -> new UpdateController(this).check()); handler.postDelayed(poll, 1000L);
    }
    private void fitSystemBars(ScrollView scroll) {
        if (Build.VERSION.SDK_INT < 30) return;
        getWindow().setDecorFitsSystemWindows(false);
        scroll.setOnApplyWindowInsetsListener((view, insets) -> {
            Insets safe = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout());
            view.setPadding(safe.left, safe.top, safe.right, safe.bottom);
            return insets;
        });
        WindowInsetsController bars = getWindow().getInsetsController();
        if (bars != null) {
            int light = WindowInsetsController.APPEARANCE_LIGHT_STATUS_BARS | WindowInsetsController.APPEARANCE_LIGHT_NAVIGATION_BARS;
            bars.setSystemBarsAppearance(light, light);
        }
        scroll.requestApplyInsets();
    }
    private LinearLayout.LayoutParams params() { return new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT); }
    private void add(LinearLayout layout, String label, Runnable action) { Button button = new Button(this); button.setText(label); button.setOnClickListener(v -> { if (!busy) action.run(); }); layout.addView(button, params()); }
    interface Work { String run() throws Exception; }
    private void run(String message, Work work) {
        if (busy) return; busy = true; status.setText(message);
        new Thread(() -> {
            String text;
            try { text = work.run(); } catch (Exception error) { text = explain(error); }
            final String result = text;
            runOnUiThread(() -> { if (!destroyed) { busy = false; status.setText(result); } });
        }, "SeraphClientUpdate").start();
    }
    private static String explain(Exception error) {
        String value = error.getMessage() == null ? error.getClass().getSimpleName() : error.getMessage();
        if (value.contains("clone_is_running")) return "共存游戏仍在运行。请正常退出游戏后再应用更新，避免中断正在提交的存档。";
        if (value.contains("client_signing_key_setup_required")) return "首次本机同步需要设置现有客户端签名身份。请点击“首次设置：导入现有客户端签名”，选择原有 PKCS#12 签名文件并输入密码。设置完成后可直接一键同步。";
        if (value.contains("allow_manager_install_source")) return "更新包已验证。请点击“允许管理器安装客户端”，在系统设置中允许此来源，然后重新应用。";
        if (value.contains("adaptation") || value.contains("fingerprint")) return "程序适配或指纹检查未通过，更新未提交。\n" + value;
        if (value.toLowerCase(java.util.Locale.ROOT).contains("downgrade")) return "Android 安装器拒绝了这次客户端版本回退，原安装已保留。请查看系统安装结果。\n" + value;
        return "更新未确认成功：" + value + "\n若客户端已安装但提交未完成，请使用“继续完成上次更新”。";
    }
    private void resume() {
        run("正在恢复上次更新……", () -> {
            UpdateController controller = new UpdateController(this); JSONObject pending = controller.pending();
            if (pending != null && pending.has("confirmation")) {
                Intent confirmation = Intent.parseUri(pending.getString("confirmation"), 0);
                runOnUiThread(() -> startActivity(confirmation)); return "请完成 Android 系统安装确认。";
            }
            if (pending != null && (pending.optString("state").equals("finalizing")||pending.optBoolean("clientCommitted"))) {
                UpdateFinalizeService.enqueue(this); return "已恢复更新提交，请查看完成状态。";
            }
            return controller.resume();
        });
    }
    @Override protected void onActivityResult(int request, int result, Intent data) {
        super.onActivityResult(request, result, data);
        if (request == OPEN_BUNDLE && result == RESULT_OK && data != null && data.getData() != null)
            run("正在读取更新包并校验签名与全部文件……", () -> "更新包已验证：" + new UpdateController(this).importBundle(data.getData()) + "\n目标版本已确认，可应用更新。");
        if (request == OPEN_SIGNING_KEY && result == RESULT_OK && data != null && data.getData() != null) {
            Uri uri = data.getData(); EditText password = new EditText(this);
            password.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD); password.setSingleLine(true);
            new AlertDialog.Builder(this).setTitle("导入现有客户端签名身份").setMessage("请输入原有 PKCS#12 文件密码。管理器只接受与已安装 Seraph 客户端一致的证书，导入后由 Android Keystore 保存签名身份。").setView(password)
                    .setNegativeButton("取消", (dialog, which) -> password.setText(""))
                    .setPositiveButton("导入", (dialog, which) -> {
                        char[] secret = password.getText().toString().toCharArray(); password.setText("");
                        run("正在校验证书并导入 Android Keystore……", () -> {
                            try (java.io.InputStream input = getContentResolver().openInputStream(uri)) {
                                if (input == null) throw new java.io.IOException("client_signing_import_unavailable");
                                new ClientSigningKey(this).importPkcs12(org.seraph.offline.updates.UpdateContract.read(input, 65536), secret);
                            } finally { java.util.Arrays.fill(secret, '\0'); }
                            return "本机签名身份已设置。官服更新后，可点击“从官服同步共存客户端”。";
                        });
                    }).show();
        }
    }
    private final Runnable poll = new Runnable() {
        @Override public void run() {
            if (destroyed) return;
            if (!busy) try {
                UpdateController controller = new UpdateController(UpdateActivity.this); JSONObject result = controller.status();
                if (result != null && !result.toString().equals(shownStatus)) { shownStatus = result.toString(); status.setText(result.getString("message")); }
                JSONObject pending = controller.pending();
                if (pending != null && pending.has("confirmation")) {
                    String id = Integer.toString(pending.getInt("sessionId"));
                    if (!id.equals(confirmationSession)) {
                        confirmationSession = id; Intent confirmation = Intent.parseUri(pending.getString("confirmation"), 0); startActivity(confirmation);
                    }
                }
            } catch (Exception error) { status.setText(explain(error)); }
            handler.postDelayed(this, 1000L);
        }
    };
    @Override protected void onSaveInstanceState(Bundle out) { out.putString("confirmationSession", confirmationSession); super.onSaveInstanceState(out); }
    @Override protected void onDestroy() { destroyed = true; handler.removeCallbacks(poll); super.onDestroy(); }
}
