package org.seraph.manager;

import android.content.BroadcastReceiver;
import android.content.Context;
import android.content.Intent;

/** Only the explicit install PendingIntent can enter this private receiver. */
public final class UpdateInstallReceiver extends BroadcastReceiver {
    @Override public void onReceive(Context context, Intent intent) {
        if (!UpdateController.INSTALL_ACTION.equals(intent.getAction())) return;
        PendingResult result = goAsync();
        new Thread(() -> {
            try { if (new UpdateController(context).installResult(intent)) UpdateFinalizeService.enqueue(context); }
            catch (Exception error) { android.util.Log.e("SeraphUpdate", "Client update finalization requires attention: " + error.getMessage()); }
            finally { result.finish(); }
        }, "SeraphUpdateInstallResult").start();
    }
}
