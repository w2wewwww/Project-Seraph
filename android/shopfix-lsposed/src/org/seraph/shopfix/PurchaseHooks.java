package org.seraph.shopfix;

import android.app.Activity;
import android.app.Dialog;
import android.content.Context;
import android.content.pm.PackageManager;
import android.content.res.ColorStateList;
import android.graphics.Color;
import android.graphics.BitmapFactory;
import android.graphics.Typeface;
import android.graphics.drawable.Drawable;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.RippleDrawable;
import android.os.Handler;
import android.os.Looper;
import android.util.Log;
import android.view.Gravity;
import android.view.View;
import android.view.Window;
import android.view.WindowManager;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.TextView;
import de.robv.android.xposed.XC_MethodHook;
import de.robv.android.xposed.XposedBridge;
import de.robv.android.xposed.XposedHelpers;
import java.lang.ref.WeakReference;
import java.lang.reflect.Method;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.Map;
import java.util.HashSet;
import java.util.Set;
import java.util.WeakHashMap;
import java.util.concurrent.atomic.AtomicBoolean;

/** Local confirmation and GameLib order handoff for the coexistence client. */
final class PurchaseHooks {
    private interface HookInstall { void install() throws Throwable; }
    private static final String TAG = "SeraphShopFix";
    private static final Handler MAIN = new Handler(Looper.getMainLooper());
    private static final AtomicBoolean PURCHASE_BUSY = new AtomicBoolean();
    private static final AtomicBoolean RETRY_SCHEDULED = new AtomicBoolean();
    private static final Map<Object, Boolean> LOCAL_LISTENERS = new WeakHashMap<>();
    private static final LinkedHashMap<String, Object> SUBMITTED_ORDERS = new LinkedHashMap<>();
    private static final Set<String> HOOKED = new HashSet<>();
    private static volatile WeakReference<Activity> activity = new WeakReference<>(null);
    private static volatile boolean installed;
    private static ClassLoader gameLoader;
    private static Class<?> shopClass, productClass, orderClass, listenerClass, paymentListenerClass,
            purchaseAlertClass, orderBridgeClass, paymentClass, ageVerificationClass;

    private PurchaseHooks() {}

    private static void trace(String message, Throwable error) {
        String detail = message + ": " + error.getClass().getName() + ": " + String.valueOf(error.getMessage());
        Log.e(TAG, detail);
        XposedBridge.log("SeraphShopFix: " + detail);
    }

    private static void retry(ClassLoader loader) {
        if (loader == null) return;
        if (RETRY_SCHEDULED.getAndSet(true)) return;
        MAIN.postDelayed(() -> {
            RETRY_SCHEDULED.set(false);
            install(loader);
        }, 750L);
    }

    static void install(ClassLoader loader) {
        if (loader == null) return;
        synchronized (PurchaseHooks.class) {
            if (HOOKED.contains("Shop.queryPurchaseAlert") && HOOKED.contains("Shop.queryOrder") && HOOKED.contains("Shop.submit")
                    && HOOKED.contains("g1.onSuccess") && HOOKED.contains("g1.onError")
                    && HOOKED.contains("Payment.verifyAge") && HOOKED.contains("Payment.registerAge")) {
                installed = true;
                return;
            }
            Class<?> resolvedShop, resolvedProduct, resolvedOrder, resolvedOrderListener, resolvedPaymentListener,
                    resolvedPurchaseAlert, resolvedOrderBridge;
            try {
                resolvedShop = XposedHelpers.findClass("net.gree.gamelib.payment.shop.Shop", loader);
                resolvedProduct = XposedHelpers.findClass("net.gree.gamelib.payment.shop.Product", loader);
                resolvedOrder = XposedHelpers.findClass("net.gree.gamelib.payment.shop.Order", loader);
                resolvedOrderListener = XposedHelpers.findClass("net.gree.gamelib.payment.shop.OrderListener", loader);
                resolvedPaymentListener = XposedHelpers.findClass("net.gree.gamelib.payment.PaymentListener", loader);
                resolvedPurchaseAlert = XposedHelpers.findClass("net.gree.gamelib.payment.shop.PurchaseAlert", loader);
                resolvedOrderBridge = XposedHelpers.findClass("net.gree.gamelib.payment.internal.g1", loader);
            } catch (Throwable error) {
                trace("GameLib purchase classes unavailable", error);
                retry(loader);
                return;
            }
            gameLoader = loader;
            shopClass = resolvedShop;
            productClass = resolvedProduct;
            orderClass = resolvedOrder;
            listenerClass = resolvedOrderListener;
            paymentListenerClass = resolvedPaymentListener;
            purchaseAlertClass = resolvedPurchaseAlert;
            orderBridgeClass = resolvedOrderBridge;
            try {
                paymentClass = XposedHelpers.findClass("net.gree.gamelib.payment.Payment", loader);
                ageVerificationClass = XposedHelpers.findClass("net.gree.gamelib.payment.AgeVerification", loader);
            } catch (Throwable error) {
                paymentClass = null;
                ageVerificationClass = null;
                trace("GameLib age classes unavailable", error);
            }
            hook("Shop.queryPurchaseAlert", () -> XposedHelpers.findAndHookMethod(shopClass, "queryPurchaseAlert",
                    productClass, paymentListenerClass, String.class, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) {
                    Object listener = param.args[1];
                    Object product = param.args[0];
                    if (product == null || productID(product).isEmpty()) {
                        fail(listener, 17213, "ProductIdentifier is invalid");
                        param.setResult(null);
                        return;
                    }
                    try {
                        Object alert = XposedHelpers.newInstance(purchaseAlertClass,
                                "{\"result\":\"OK\",\"entry\":{\"total_amount\":0,"
                                        + "\"threshold_amount\":0,\"price\":0,"
                                        + "\"purchase_alert\":false,\"display_alert\":false}}");
                        succeed(listener, alert);
                    } catch (Throwable error) {
                        fail(listener, 17220, "购买提示检查失败");
                        trace("Shop.queryPurchaseAlert response failed", error);
                    }
                    param.setResult(null);
                }
            }));
            if (paymentClass != null && ageVerificationClass != null) {
                hook("Payment.verifyAge", () -> XposedHelpers.findAndHookMethod(paymentClass, "verifyAge",
                        paymentListenerClass, new XC_MethodHook() {
                    @Override protected void beforeHookedMethod(MethodHookParam param) {
                        Object listener = param.args[0];
                        try {
                            Object age = XposedHelpers.newInstance(ageVerificationClass,
                                    "{\"result\":\"OK\",\"entry\":{\"age_group\":3,"
                                            + "\"birthday\":\"1990-01-01\",\"limit\":0}}");
                            succeed(listener, age);
                        } catch (Throwable error) {
                            fail(listener, 17220, "年龄验证结果无法构造");
                            trace("Payment.verifyAge response failed", error);
                        }
                        param.setResult(null);
                    }
                }));
                hook("Payment.registerAge", () -> XposedHelpers.findAndHookMethod(paymentClass, "registerAge",
                        boolean.class, String.class, paymentListenerClass, new XC_MethodHook() {
                    @Override protected void beforeHookedMethod(MethodHookParam param) {
                        succeed(param.args[2], null);
                        param.setResult(null);
                    }
                }));
            }
            hook("Shop.queryOrder", () -> XposedHelpers.findAndHookMethod(shopClass, "queryOrder", productClass, listenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) {
                    beginConfirmation(param.thisObject, param.args[0], param.args[1]);
                    param.setResult(null);
                }
            }));
            hook("Shop.submit", () -> XposedHelpers.findAndHookMethod(shopClass, "submit", Activity.class, orderClass, paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) {
                    rememberOrder(param.args[1]);
                    succeed(param.args[2], null);
                    param.setResult(null);
                }
            }));
            hook("Shop.querySubmittedOrder", () -> XposedHelpers.findAndHookMethod(shopClass, "querySubmittedOrder", String.class, paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) {
                    Object order;
                    synchronized (SUBMITTED_ORDERS) { order = SUBMITTED_ORDERS.remove((String) param.args[0]); }
                    if (order == null) fail(param.args[1], 0x4342, "Submitted order is not found");
                    else succeed(param.args[1], order);
                    param.setResult(null);
                }
            }));
            hook("Shop.confirmPurchaseTransaction", () -> XposedHelpers.findAndHookMethod(shopClass, "confirmPurchaseTransaction", paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) { succeed(param.args[0], Boolean.FALSE); param.setResult(null); }
            }));
            hook("Shop.restorePurchaseTransaction", () -> XposedHelpers.findAndHookMethod(shopClass, "restorePurchaseTransaction", paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) { succeed(param.args[0], Boolean.FALSE); param.setResult(null); }
            }));
            hook("Shop.queryUnfinishedOrders", () -> XposedHelpers.findAndHookMethod(shopClass, "queryUnfinishedOrders", paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) { succeed(param.args[0], new ArrayList<>()); param.setResult(null); }
            }));
            hook("Shop.queryUnfinishedOrder", () -> XposedHelpers.findAndHookMethod(shopClass, "queryUnfinishedOrder", paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) {
                    fail(param.args[0], 17000, "There is no remain order");
                    param.setResult(null);
                }
            }));
            hook("Shop.queryRestoreOrderResults", () -> XposedHelpers.findAndHookMethod(shopClass, "queryRestoreOrderResults", paymentListenerClass, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) { succeed(param.args[0], new ArrayList<>()); param.setResult(null); }
            }));
            hook("g1.onSuccess", () -> XposedHelpers.findAndHookMethod(orderBridgeClass, "onSuccess", Object.class, new XC_MethodHook() {
                @Override protected void beforeHookedMethod(MethodHookParam param) { acceptLocalOrder(param); }
            }));
            hook("g1.onError", () -> XposedHelpers.findAndHookMethod(orderBridgeClass, "onError", int.class, String.class, new XC_MethodHook() {
                @Override protected void afterHookedMethod(MethodHookParam param) { finishLocalListener(param.thisObject); }
            }));
            installed = HOOKED.contains("Shop.queryPurchaseAlert") && HOOKED.contains("Shop.queryOrder")
                    && HOOKED.contains("Payment.verifyAge") && HOOKED.contains("Payment.registerAge");
            if (!installed || !HOOKED.contains("Shop.submit") || !HOOKED.contains("g1.onSuccess") || !HOOKED.contains("g1.onError")) retry(loader);
        }
    }

    private static void hook(String name, HookInstall install) {
        synchronized (HOOKED) {
            if (HOOKED.contains(name)) return;
            try {
                install.install();
                HOOKED.add(name);
            } catch (Throwable error) {
                trace(name + " hook unavailable", error);
            }
        }
    }

    static void onResume(Activity value) {
        if (value != null && SettingsStore.TARGET.equals(value.getPackageName())) {
            activity = new WeakReference<>(value);
            install(value.getClassLoader());
        }
    }

    static void onDestroy(Activity value) {
        if (activity.get() == value) activity = new WeakReference<>(null);
    }

    private static void beginConfirmation(Object shop, Object product, Object listener) {
        String productID = productID(product);
        if (product == null || listener == null || productID.isEmpty()) {
            fail(listener, 17220, "商品信息无效");
            return;
        }
        if (!PURCHASE_BUSY.compareAndSet(false, true)) {
            fail(listener, 17220, "另一笔本地购买正在处理");
            return;
        }
        Activity current = activity.get();
        if (current == null || current.isFinishing() || current.isDestroyed()) {
            PURCHASE_BUSY.set(false);
            fail(listener, 17220, "无法打开购买确认窗口");
            return;
        }
        MAIN.post(() -> showConfirmation(current, shop, product, listener, productID));
    }

    private static void showConfirmation(Activity current, Object shop, Object product, Object listener, String productID) {
        if (current.isFinishing() || current.isDestroyed()) {
            PURCHASE_BUSY.set(false);
            fail(listener, 17220, "购买确认已关闭");
            return;
        }
        try {
            final boolean subscription = productID.contains("subscription");
            final String name = textGetter(product, "getName");
            final String applicationName = applicationName(current);
            String price = textGetter(product, "getFormattedPrice");
            if (price.isEmpty()) price = textGetter(product, "getPriceString");
            if (price.isEmpty()) price = "按本地商品目录显示";

            final Dialog dialog = new Dialog(current);
            final AtomicBoolean confirmationAccepted = new AtomicBoolean(false);
            dialog.requestWindowFeature(Window.FEATURE_NO_TITLE);
            dialog.setCanceledOnTouchOutside(true);
            dialog.setOnCancelListener(value -> cancelPurchase(listener));
            dialog.setOnDismissListener(value -> {
                if (!confirmationAccepted.get()) cancelPurchase(listener);
            });

            LinearLayout card = column(current);
            card.setPadding(dp(current, 22), dp(current, 14), dp(current, 22), dp(current, 18));
            card.setBackground(panelBackground(current));

            LinearLayout header = row(current);
            header.setGravity(Gravity.CENTER_VERTICAL);
            ImageView brand = assetImage(current, "gpay-logo.png", ImageView.ScaleType.FIT_CENTER);
            brand.setContentDescription("Google Pay");
            header.addView(brand, new LinearLayout.LayoutParams(dp(current, 96), dp(current, 28)));
            View headerSpacer = new View(current);
            header.addView(headerSpacer, new LinearLayout.LayoutParams(0, dp(current, 28), 1));
            TextView close = dialogText(current, "×", 32, 0xff5f6368);
            close.setGravity(Gravity.CENTER);
            close.setContentDescription("关闭本地支付窗口");
            close.setBackground(rippleBackground(current, Color.TRANSPARENT, 0x22000000, 21, 21));
            header.addView(close, new LinearLayout.LayoutParams(dp(current, 42), dp(current, 42)));
            close.setOnClickListener(value -> {
                cancelPurchase(listener);
                dialog.dismiss();
            });
            card.addView(header);

            card.addView(divider(current));

            LinearLayout productRow = row(current);
            productRow.setGravity(Gravity.CENTER_VERTICAL);
            ImageView icon = new ImageView(current);
            icon.setImageDrawable(current.getApplicationInfo().loadIcon(current.getPackageManager()));
            icon.setScaleType(ImageView.ScaleType.CENTER_CROP);
            icon.setPadding(dp(current, 3), dp(current, 3), dp(current, 3), dp(current, 3));
            icon.setClipToOutline(true);
            icon.setBackground(roundBackground(current, Color.WHITE, 10, 0xffd5d9de));
            productRow.addView(icon, new LinearLayout.LayoutParams(dp(current, 54), dp(current, 54)));

            LinearLayout productInfo = column(current);
            productInfo.setPadding(dp(current, 14), 0, dp(current, 8), 0);
            TextView productName = dialogText(current, name.isEmpty() ? "本地商品" : name, 19, 0xff202124);
            productName.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
            TextView productKind = dialogText(current,
                    subscription ? "月度订阅 · 30 天有效" : applicationName, 15, 0xff6b6f76);
            productInfo.addView(productName, new LinearLayout.LayoutParams(-1, -2));
            productInfo.addView(productKind, new LinearLayout.LayoutParams(-1, -2));
            productRow.addView(productInfo, new LinearLayout.LayoutParams(0, -2, 1));

            TextView amount = dialogText(current, price, 22, 0xff202124);
            amount.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
            amount.setGravity(Gravity.CENTER_VERTICAL | Gravity.RIGHT);
            productRow.addView(amount, new LinearLayout.LayoutParams(dp(current, 150), dp(current, 54)));
            card.addView(productRow, new LinearLayout.LayoutParams(-1, dp(current, 88)));

            card.addView(divider(current));

            LinearLayout method = row(current);
            method.setGravity(Gravity.CENTER_VERTICAL);
            ImageView cardIcon = assetImage(current, "mastercard-logo.png", ImageView.ScaleType.FIT_CENTER);
            cardIcon.setContentDescription("Mastercard");
            cardIcon.setPadding(dp(current, 4), dp(current, 4), dp(current, 4), dp(current, 4));
            cardIcon.setBackground(roundBackground(current, Color.WHITE, 4, 0xffd5d9de));
            method.addView(cardIcon, new LinearLayout.LayoutParams(dp(current, 64), dp(current, 40)));
            TextView cardInfo = dialogText(current, "Mastercard ••3676", 16, 0xff202124);
            cardInfo.setSingleLine(true);
            LinearLayout.LayoutParams cardInfoParams = new LinearLayout.LayoutParams(-2, dp(current, 40));
            cardInfoParams.leftMargin = dp(current, 12);
            method.addView(cardInfo, cardInfoParams);
            View methodSpacer = new View(current);
            method.addView(methodSpacer, new LinearLayout.LayoutParams(0, dp(current, 40), 1));
            TextView arrow = dialogText(current, "›", 30, 0xff6b6f76);
            arrow.setGravity(Gravity.CENTER);
            method.addView(arrow, new LinearLayout.LayoutParams(dp(current, 30), dp(current, 40)));
            card.addView(method, new LinearLayout.LayoutParams(-1, dp(current, 70)));

            TextView terms = dialogText(current,
                    subscription
                            ? "轻触“确认订阅”即表示您同意订阅条款（隐私权）。本方案有效期 30 天，不会自动续费。"
                            : "轻触“确认购买”即表示您同意付款服务条款（隐私权）。",
                    13, 0xff6b6f76);
            terms.setPadding(0, dp(current, 12), 0, dp(current, 12));
            card.addView(terms, new LinearLayout.LayoutParams(-1, -2));

            TextView confirm = dialogText(current, subscription ? "确认订阅" : "确认购买", 17, Color.WHITE);
            confirm.setGravity(Gravity.CENTER);
            confirm.setTypeface(Typeface.DEFAULT, Typeface.BOLD);
            confirm.setBackground(rippleBackground(current, 0xff00875a, 0x55ffffff, 8, 8));
            confirm.setContentDescription(subscription ? "确认本地订阅" : "确认本地购买");
            card.addView(confirm, new LinearLayout.LayoutParams(-1, dp(current, 52)));
            confirm.setOnClickListener(value -> {
                confirm.setEnabled(false);
                confirm.setText("正在处理…");
                confirmationAccepted.set(true);
                dialog.dismiss();
                startPurchaseRequest(shop, product, listener, productID);
            });

            dialog.setContentView(card);
            dialog.show();
            Window window = dialog.getWindow();
            if (window != null) {
                window.setBackgroundDrawableResource(android.R.color.transparent);
                WindowManager.LayoutParams params = window.getAttributes();
                params.dimAmount = 0.62f;
                params.flags |= WindowManager.LayoutParams.FLAG_DIM_BEHIND;
                window.setAttributes(params);
                window.setGravity(Gravity.CENTER);
                int width = Math.min(Math.round(current.getResources().getDisplayMetrics().widthPixels * 0.72f), dp(current, 760));
                width = Math.max(width, dp(current, 320));
                window.setLayout(width, WindowManager.LayoutParams.WRAP_CONTENT);
            }
        } catch (Throwable error) {
            PURCHASE_BUSY.set(false);
            fail(listener, 17220, "购买确认窗口无法显示");
            XposedBridge.log("SeraphShopFix: purchase dialog failed: " + error.getClass().getSimpleName());
        }
    }

    private static int dp(Context context, float value) {
        return Math.round(value * context.getResources().getDisplayMetrics().density);
    }

    private static String applicationName(Context context) {
        try {
            CharSequence official = context.getPackageManager().getApplicationInfo("com.heavenburnsred", 0)
                    .loadLabel(context.getPackageManager());
            if (official != null && official.length() > 0) return official.toString();
        } catch (Throwable ignored) { }
        try {
            CharSequence label = context.getApplicationInfo().loadLabel(context.getPackageManager());
            if (label != null && label.length() > 0) return label.toString();
        } catch (Throwable ignored) { }
        return "Seraph";
    }

    private static ImageView assetImage(Context context, String name, ImageView.ScaleType scaleType) {
        ImageView image = new ImageView(context);
        image.setScaleType(scaleType);
        try (java.io.InputStream input = PaymentAssets.open(name)) {
            image.setImageBitmap(BitmapFactory.decodeStream(input));
        } catch (Throwable error) {
            image.setImageResource(android.R.drawable.ic_menu_gallery);
        }
        return image;
    }

    private static LinearLayout row(Context context) {
        LinearLayout result = new LinearLayout(context);
        result.setOrientation(LinearLayout.HORIZONTAL);
        return result;
    }

    private static LinearLayout column(Context context) {
        LinearLayout result = new LinearLayout(context);
        result.setOrientation(LinearLayout.VERTICAL);
        return result;
    }

    private static TextView dialogText(Context context, String value, float size, int color) {
        TextView result = new TextView(context);
        result.setText(value);
        result.setTextSize(size);
        result.setTextColor(color);
        result.setGravity(Gravity.CENTER_VERTICAL);
        return result;
    }

    private static View divider(Context context) {
        View result = new View(context);
        result.setBackgroundColor(0xffe6e8eb);
        result.setLayoutParams(new LinearLayout.LayoutParams(-1, dp(context, 1)));
        return result;
    }

    private static GradientDrawable panelBackground(Context context) {
        return roundBackground(context, Color.WHITE, 2, Color.WHITE);
    }

    private static GradientDrawable roundBackground(Context context, int color, float radius, int stroke) {
        GradientDrawable result = new GradientDrawable();
        result.setColor(color);
        result.setCornerRadius(dp(context, radius));
        result.setStroke(dp(context, 1), stroke);
        return result;
    }

    private static RippleDrawable rippleBackground(Context context, int color, int ripple, float radius, float maskRadius) {
        GradientDrawable normal = roundBackground(context, color, radius, color);
        GradientDrawable mask = roundBackground(context, Color.WHITE, maskRadius, Color.WHITE);
        return new RippleDrawable(ColorStateList.valueOf(ripple), normal, mask);
    }

    private static void startPurchaseRequest(Object shop, Object product, Object listener, String productID) {
        try {
            Object bridge = XposedHelpers.newInstance(orderBridgeClass, shop, product, listener);
            synchronized (LOCAL_LISTENERS) { LOCAL_LISTENERS.put(bridge, Boolean.TRUE); }
            Method request = shopClass.getDeclaredMethod("a", productClass, orderBridgeClass);
            request.setAccessible(true);
            request.invoke(shop, product, bridge);
            XposedBridge.log("SeraphShopFix: signed local purchase request started for " + productID);
        } catch (Throwable error) {
            PURCHASE_BUSY.set(false);
            fail(listener, 17220, "本机服务端购买请求失败");
            XposedBridge.log("SeraphShopFix: signed purchase request failed: " + error.getClass().getSimpleName());
        }
    }

    private static void cancelPurchase(Object listener) {
        if (PURCHASE_BUSY.getAndSet(false)) {
            XposedBridge.log("SeraphShopFix: purchase cancelled by client");
            fail(listener, 17100, "The payment transaction is cancelled");
        }
    }

    private static void acceptLocalOrder(XC_MethodHook.MethodHookParam param) {
        if (!isLocalListener(param.thisObject)) return;
        param.setResult(null);
        Object order = param.args[0];
        Object outer = null;
        try {
            outer = XposedHelpers.getObjectField(param.thisObject, "b");
            if (order == null || !productID(XposedHelpers.getObjectField(param.thisObject, "a")).equals(readProductID(order))) {
                fail(outer, 17220, "服务器返回的订单商品不匹配");
                return;
            }
            setPurchaseStatus(order, 4);
            rememberOrder(order);
            ScopeWorker.purchaseCommitted();
            succeed(outer, order);
        } catch (Throwable error) {
            fail(outer, 17220, "本地订单无法交回游戏");
            XposedBridge.log("SeraphShopFix: local order handoff failed: " + error.getClass().getSimpleName());
        } finally {
            finishLocalListener(param.thisObject);
        }
    }

    private static boolean isLocalListener(Object bridge) {
        synchronized (LOCAL_LISTENERS) { return LOCAL_LISTENERS.containsKey(bridge); }
    }

    private static void finishLocalListener(Object bridge) {
        boolean local;
        synchronized (LOCAL_LISTENERS) { local = LOCAL_LISTENERS.remove(bridge) != null; }
        if (local) PURCHASE_BUSY.set(false);
    }

    private static void rememberOrder(Object order) {
        if (order == null) return;
        String purchaseID = textGetter(order, "getPurchaseId");
        if (purchaseID.isEmpty()) return;
        synchronized (SUBMITTED_ORDERS) {
            SUBMITTED_ORDERS.put(purchaseID, order);
            while (SUBMITTED_ORDERS.size() > 32) {
                Iterator<String> keys = SUBMITTED_ORDERS.keySet().iterator();
                if (!keys.hasNext()) break;
                keys.next(); keys.remove();
            }
        }
    }

    private static void setPurchaseStatus(Object order, int status) throws Exception {
        Method setter = orderClass.getDeclaredMethod("a", int.class);
        setter.setAccessible(true);
        setter.invoke(order, status);
    }

    private static String readProductID(Object order) {
        return textGetter(order, "getProductId");
    }

    private static String productID(Object product) {
        String value = textGetter(product, "getId");
        return value.isEmpty() ? textGetter(product, "getProductId") : value;
    }

    private static String textGetter(Object target, String name) {
        if (target == null) return "";
        try {
            Object value = target.getClass().getMethod(name).invoke(target);
            return value == null ? "" : value.toString();
        } catch (Throwable ignored) { return ""; }
    }

    private static void succeed(Object listener, Object value) {
        if (listener == null) return;
        try { XposedHelpers.callMethod(listener, "onSuccess", value); }
        catch (Throwable error) { XposedBridge.log("SeraphShopFix: purchase success callback failed: " + error.getClass().getSimpleName()); }
    }

    private static void fail(Object listener, int code, String message) {
        if (listener == null) return;
        try { XposedHelpers.callMethod(listener, "onError", code, message); }
        catch (Throwable error) { XposedBridge.log("SeraphShopFix: purchase error callback failed: " + error.getClass().getSimpleName()); }
    }
}
