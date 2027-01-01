package org.seraph.offline;

import android.app.Activity;
import android.app.AlertDialog;
import android.content.Intent;
import android.os.Bundle;
import android.util.Log;
import android.widget.TextView;
import android.view.Gravity;

/** Validates bootstrap before entering Unity; failures show UI without loading Unity. */
public final class SeraphActivity extends Activity {
    public static final String ACTION_NETWORK_BOUNDARY_PROBE_ONLY =
            "org.seraph.offline.action.NETWORK_BOUNDARY_PROBE_ONLY";
    private Thread prelaunchWorker;
    private boolean launchCommitted;
    private boolean networkBoundaryProbeOnly;
    @Override
    protected void onCreate(Bundle state) {
        super.onCreate(state);
        networkBoundaryProbeOnly = ACTION_NETWORK_BOUNDARY_PROBE_ONLY.equals(getIntent().getAction());
        TextView progress = new TextView(this);
        progress.setGravity(Gravity.CENTER);
        progress.setText(networkBoundaryProbeOnly ? "正在核对应用 UID 网络边界…" : "正在核对离线模块与本机资源…");
        setContentView(progress);
        prelaunchWorker = new Thread(() -> {
            try {
                NativeBootstrap.initialize(getApplicationContext());
                runOnUiThread(() -> {
                    if (isFinishing() || isDestroyed()) { NativeBootstrap.cancelResources(); return; }
                    if (networkBoundaryProbeOnly) showNetworkBoundaryResult(progress);
                    else enterGame();
                });
            } catch (Exception | LinkageError error) {
                runOnUiThread(() -> {
                    if (isFinishing() || isDestroyed()) return;
                    showFailure(error);
                });
            }
        }, "SeraphPrelaunch");
        prelaunchWorker.start();
    }

    private void showNetworkBoundaryResult(TextView progress) {
        progress.setText("应用 UID 网络边界验收完成");
        new AlertDialog.Builder(this).setTitle("应用 UID 网络边界")
                .setMessage(NativeBootstrap.networkBoundaryStatus() +
                        "\n\n仅验证本地游戏与 SDK 回环端口；资源和其他 HTTPS 请求沿用系统网络栈，未启动 Unity，也未发送 SDK 或游戏请求。")
                .setCancelable(false).setPositiveButton("关闭", (dialog, which) -> finish()).show();
    }

    private void enterGame() {
            Intent game = new Intent(this, SeraphGameActivity.class);
            game.setAction(getIntent().getAction());
            game.setDataAndType(getIntent().getData(), getIntent().getType());
            if (getIntent().getExtras() != null) game.putExtras(getIntent().getExtras());
            game.addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP | Intent.FLAG_ACTIVITY_SINGLE_TOP);
            startActivity(game);
            launchCommitted = true;
            finish();
    }

    @Override
    protected void onDestroy() {
        if (!launchCommitted) {
            if (prelaunchWorker != null) prelaunchWorker.interrupt();
            NativeBootstrap.cancelResources();
        }
        super.onDestroy();
    }

    private void showFailure(Throwable error) {
            Log.e("SeraphBootstrap", "Bootstrap failed before Unity startup", error);
            new AlertDialog.Builder(this).setTitle("Seraph 离线模块")
                    .setMessage("离线模块启动失败：" + error.getMessage())
                    .setCancelable(false).setPositiveButton("退出", (dialog, which) -> finish()).show();
    }
}
