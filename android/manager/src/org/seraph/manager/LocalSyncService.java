package org.seraph.manager;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import android.os.IBinder;
import org.json.JSONObject;

/** One foreground operation covers extraction, rebuild, signing, install and finalization. */
public final class LocalSyncService extends Service {
    private static final String CHANNEL = "seraph_local_client_sync";
    private static final int NOTIFICATION = 18445;
    private volatile boolean running;
    static void enqueue(Context context) {
        enqueue(context,false);
    }
    static void enqueue(Context context,boolean masterOnly) {
        Intent intent = new Intent(context, LocalSyncService.class).putExtra("masterOnly",masterOnly);
        if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent); else context.startService(intent);
    }
    @Override public IBinder onBind(Intent intent) { return null; }
    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        NotificationManager manager = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= 26) manager.createNotificationChannel(new NotificationChannel(CHANNEL, "从官服同步共存客户端", NotificationManager.IMPORTANCE_LOW));
        PendingIntent open = PendingIntent.getActivity(this, NOTIFICATION, new Intent(this, UpdateActivity.class),
                PendingIntent.FLAG_UPDATE_CURRENT | PendingIntent.FLAG_IMMUTABLE);
        Notification.Builder notice = Build.VERSION.SDK_INT >= 26 ? new Notification.Builder(this, CHANNEL) : new Notification.Builder(this);
        startForeground(NOTIFICATION, notice.setContentTitle("正在同步客户端、master 与私服").setContentText("同步后自动启动私服并等待健康检查，请在更新页查看进度")
                .setSmallIcon(android.R.drawable.stat_sys_download).setContentIntent(open).setOngoing(true).build());
        if (!running) {
            running = true;
            new Thread(() -> {
                try {
                    UpdateController controller = new UpdateController(this); JSONObject pending = controller.pending();
                    if (pending != null) controller.resume();
                    else {
                        if(intent!=null&&intent.getBooleanExtra("masterOnly",false))controller.prepareMasterOnly();
                        else if(controller.prepareOfficial())controller.applyRoot();
                        if(controller.pending()!=null)controller.resume();
                    }
                } catch (Exception error) {
                    try { new UpdateController(this).reportFailure(error); }
                    catch (Exception failed) { android.util.Log.e("SeraphUpdate", "Cannot report local sync: " + failed.getMessage()); }
                } finally { running = false; stopForeground(true); UpdateNotifications.report(this); stopSelf(); }
            }, "SeraphLocalClientSync").start();
        }
        return START_NOT_STICKY;
    }
}
