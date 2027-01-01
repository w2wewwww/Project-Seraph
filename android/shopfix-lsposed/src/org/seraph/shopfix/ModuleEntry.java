package org.seraph.shopfix;

import android.app.Activity;
import android.app.Application;
import android.content.Context;
import android.util.Log;
import android.view.MotionEvent;
import de.robv.android.xposed.IXposedHookLoadPackage;
import de.robv.android.xposed.XC_MethodHook;
import de.robv.android.xposed.XposedBridge;
import de.robv.android.xposed.XposedHelpers;
import de.robv.android.xposed.callbacks.XC_LoadPackage;

public final class ModuleEntry implements IXposedHookLoadPackage {
    private static final String TAG = "SeraphShopFix";
    @Override public void handleLoadPackage(XC_LoadPackage.LoadPackageParam target) throws Throwable {
        if (!SettingsStore.TARGET.equals(target.packageName) || !SettingsStore.TARGET.equals(target.processName)) return;
        try {
            System.loadLibrary("seraph_shopfix");
            XposedBridge.log("SeraphShopFix: scoped module loaded; armed=" + NativeController.arm(target.packageName, target.processName));
            PurchaseHooks.install(target.classLoader);
            XposedHelpers.findAndHookMethod(Application.class, "attach", Context.class, new XC_MethodHook() {
                @Override protected void afterHookedMethod(MethodHookParam parameter) {
                    start((Context) parameter.args[0]);
                }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "onResume", new XC_MethodHook() {
                @Override protected void afterHookedMethod(MethodHookParam parameter) {
                    Activity activity = (Activity) parameter.thisObject;
                    if (!SettingsStore.TARGET.equals(activity.getPackageName())) return;
                    start(activity);
                    PurchaseHooks.onResume(activity);
                    try { GamePanel.attach(activity); } catch (Throwable error) { XposedBridge.log("SeraphShopFix: panel attach failed: " + error.getClass().getSimpleName()); }
                }
            });
            XposedHelpers.findAndHookMethod(Activity.class, "dispatchTouchEvent", MotionEvent.class, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam parameter) {
                    Activity activity = (Activity) parameter.thisObject;
                    if (SettingsStore.TARGET.equals(activity.getPackageName())) {
                        GamePanel.observeTouch(activity, (MotionEvent) parameter.args[0]);
                    }
                }
            });
            for (String name : new String[]{"onPause", "onDestroy"}) XposedHelpers.findAndHookMethod(Activity.class, name, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam parameter) {
                    Activity activity = (Activity) parameter.thisObject;
                    GamePanel.detach(activity);
                    if ("onDestroy".equals(name)) PurchaseHooks.onDestroy(activity);
                }
            });
        } catch (Throwable error) {
            Log.e(TAG, "module failed", error);
            XposedBridge.log("SeraphShopFix: module failed: " + error.getClass().getSimpleName());
        }
    }
    private static void start(Context context) {
        try {
            PurchaseHooks.install(context.getClassLoader());
            ScopeWorker.start(SettingsStore.get(context));
        }
        catch (Throwable error) { XposedBridge.log("SeraphShopFix: settings unavailable: " + error.getClass().getSimpleName()); }
    }
}
