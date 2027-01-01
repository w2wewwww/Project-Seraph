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

/** Large verified resource copies run outside the install broadcast's short lifetime. */
public final class UpdateFinalizeService extends Service {
    private static final String CHANNEL = "seraph_client_updates";
    private static final int NOTIFICATION = 18444;
    private volatile boolean running;
    static void enqueue(Context context) {
        Intent intent = new Intent(context, UpdateFinalizeService.class);
        if (Build.VERSION.SDK_INT >= 26) context.startForegroundService(intent); else context.startService(intent);
    }
    @Override public IBinder onBind(Intent intent) { return null; }
    @Override public int onStartCommand(Intent intent, int flags, int startId) {
        NotificationManager manager = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= 26) manager.createNotificationChannel(new NotificationChannel(CHANNEL, "Seraph 客户端更新", NotificationManager.IMPORTANCE_LOW));
        Intent page = new Intent(this, UpdateActivity.class); PendingIntent open = PendingIntent.getActivity(this, NOTIFICATION, page,
                PendingIntent.FLAG_UPDATE_CURRENT | (Build.VERSION.SDK_INT >= 23 ? PendingIntent.FLAG_IMMUTABLE : 0));
        Notification.Builder notification = Build.VERSION.SDK_INT >= 26 ? new Notification.Builder(this, CHANNEL) : new Notification.Builder(this);
        startForeground(NOTIFICATION, notification.setContentTitle("正在同步并启动私服").setContentText("正在提交更新、同步 master 并等待健康检查")
                .setSmallIcon(android.R.drawable.stat_sys_download).setContentIntent(open).setOngoing(true).build());
        if (!running) {
            running = true;
            new Thread(() -> {
                try { new UpdateController(this).resume(); }
                catch (Exception error) {
                    try { new UpdateController(this).reportFailure(error); }
                    catch (Exception second) { android.util.Log.e("SeraphUpdate", "Cannot report update failure: " + second.getMessage()); }
                } finally { running = false; stopForeground(true); UpdateNotifications.report(this); stopSelf(); }
            }, "SeraphUpdateFinalize").start();
        }
        return START_NOT_STICKY;
    }
}
