package org.seraph.offlinehelper;

import android.app.Activity;
import android.app.Application;
import android.content.Context;
import android.os.Handler;
import android.os.Looper;
import android.view.MotionEvent;
import de.robv.android.xposed.IXposedHookLoadPackage;
import de.robv.android.xposed.XC_MethodHook;
import de.robv.android.xposed.XposedBridge;
import de.robv.android.xposed.XposedHelpers;
import de.robv.android.xposed.callbacks.XC_LoadPackage;

public final class ModuleEntry implements IXposedHookLoadPackage {
    private static boolean started;
    static volatile String preferenceStatus = "等待读取游戏内设置";

    @Override public void handleLoadPackage(XC_LoadPackage.LoadPackageParam target) throws Throwable {
        if (!ConfigModel.TARGET.equals(target.packageName) || !ConfigModel.TARGET.equals(target.processName)) return;
        try {
            System.loadLibrary("seraph_offlinehelper");
            boolean armed = NativeController.arm(target.packageName, target.processName);
            XposedBridge.log("SeraphOfflineHelper: scoped module loaded; armed=" + armed + "; runtime=" + NativeController.status());
            XposedHelpers.findAndHookMethod(Application.class, "attach", Context.class, new XC_MethodHook() {
                @Override protected void afterHookedMethod(MethodHookParam parameter) { startPreferences((Context) parameter.args[0]); }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "onResume", new XC_MethodHook() {
                @Override protected void afterHookedMethod(MethodHookParam parameter) {
                    Activity activity = (Activity) parameter.thisObject;
                    if (!ConfigModel.TARGET.equals(activity.getPackageName())) return;
                    startPreferences(activity);
                    try { GamePanel.attach(activity); }
                    catch (Throwable error) { XposedBridge.log("SeraphOfflineHelper: panel attach failed: " + error); }
                }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "dispatchTouchEvent", MotionEvent.class, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam parameter) {
                    Activity activity = (Activity) parameter.thisObject;
                    if (ConfigModel.TARGET.equals(activity.getPackageName())) {
                        GamePanel.observeTouch(activity, (MotionEvent) parameter.args[0]);
                    }
                }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "onPause", new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam parameter) { GamePanel.detach((Activity) parameter.thisObject); }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "onDestroy", new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam parameter) { GamePanel.detach((Activity) parameter.thisObject); }
            });
        } catch (Throwable error) { XposedBridge.log("SeraphOfflineHelper: module failed: " + error.getClass().getName() + ": " + error.getMessage()); }
    }

    private static synchronized void startPreferences(Context context) {
        if (started) return;
        try {
            final ConfigStore store = ConfigStore.get(context);
            started = true;
            preferenceStatus = store.status();
            final Handler handler = new Handler(Looper.getMainLooper());
            handler.post(new Runnable() {
                @Override public void run() {
                    if (!store.needsMigration()) return;
                    store.refreshLegacy();
                    if (store.needsMigration()) handler.postDelayed(this, 1000);
                }
            });
        } catch (Throwable error) {
            NativeController.pause(true);
            preferenceStatus = "游戏内设置读取失败：" + error.getClass().getSimpleName();
            XposedBridge.log("SeraphOfflineHelper: preferences failed: " + error);
        }
    }
}
