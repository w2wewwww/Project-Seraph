package org.seraph.manager;

import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.content.Context;
import android.content.Intent;
import android.os.Build;
import org.json.JSONObject;

/** The durable update page remains available if notification permission is disabled. */
final class UpdateNotifications {
    private static final String CHANNEL="seraph_sync_results";
    private static final int RESULT=18446;
    static void report(Context context) {
        try {
            JSONObject status=new UpdateController(context).status();
            if(status==null)return;
            String state=status.optString("state");
            if(!state.equals("complete")&&!state.equals("partial-failure")&&!state.equals("failed"))return;
            boolean ok=state.equals("complete");String message=status.getString("message");
            NotificationManager manager=(NotificationManager)context.getSystemService(Context.NOTIFICATION_SERVICE);
            if(Build.VERSION.SDK_INT>=26)manager.createNotificationChannel(new NotificationChannel(CHANNEL,"Seraph 同步结果",NotificationManager.IMPORTANCE_DEFAULT));
            PendingIntent open=PendingIntent.getActivity(context,RESULT,new Intent(context,UpdateActivity.class),PendingIntent.FLAG_UPDATE_CURRENT|PendingIntent.FLAG_IMMUTABLE);
            Notification.Builder notice=Build.VERSION.SDK_INT>=26?new Notification.Builder(context,CHANNEL):new Notification.Builder(context);
            manager.notify(RESULT,notice.setContentTitle(ok?"同步完成，私服健康检查通过":"同步未全部完成，请查看结果")
                    .setContentText(message).setStyle(new Notification.BigTextStyle().bigText(message)).setContentIntent(open)
                    .setSmallIcon(ok?android.R.drawable.stat_sys_download_done:android.R.drawable.stat_notify_error).setAutoCancel(true).build());
        } catch(Exception error){android.util.Log.w("SeraphUpdate","Result notification unavailable: "+error.getClass().getSimpleName());}
    }
    private UpdateNotifications() {}
}
