package org.seraph.shopfix;

import android.app.Activity;
import android.content.SharedPreferences;
import android.graphics.Rect;
import android.graphics.Typeface;
import android.graphics.drawable.GradientDrawable;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.os.SystemClock;
import android.text.InputType;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewGroup;
import android.view.ViewTreeObserver;
import android.view.WindowInsets;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import de.robv.android.xposed.XposedBridge;
import java.util.List;
import java.util.Map;

/** Steam-style in-game views opened by a rapid tap gesture in the top-left corner. */
final class GamePanel {
    private static GamePanel current;
    private final Activity activity;
    private final FrameLayout root;
    private final SharedPreferences positions;
    private final SettingsStore store;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private FrameLayout panel;
    private TextView title;
    private TextView status;
    private CheckBox enabled;
    private final CheckBox[] switches = new CheckBox[5];
    private final TextView[] rows = new TextView[5];
    private EditText origin, token;
    private boolean detached;
    private int rapidTapCount;
    private long rapidTapStart;
    private final ViewTreeObserver.OnGlobalLayoutListener layout = this::fitViews;
    private final Runnable refresh = new Runnable() {
        @Override public void run() { if (!detached && panel != null) { updateStatus(); handler.postDelayed(this, 1500); } }
    };
    static void attach(Activity activity) {
        if (current != null && current.activity == activity && !current.detached) return;
        if (current != null) current.remove();
        removeLegacyDiagnosticControl(activity.getWindow().getDecorView());
        current = new GamePanel(activity);
    }
    static void detach(Activity activity) { if (current != null && current.activity == activity) { current.remove(); current = null; } }
    private static void removeLegacyDiagnosticControl(View view) {
        if (!(view instanceof ViewGroup)) return;
        ViewGroup group = (ViewGroup) view;
        for (int i = group.getChildCount() - 1; i >= 0; i--) {
            View child = group.getChildAt(i);
            if (child instanceof TextView && "Seraph · 接入诊断".contentEquals(((TextView) child).getText())) {
                group.removeViewAt(i);
            } else {
                removeLegacyDiagnosticControl(child);
            }
        }
    }
    private GamePanel(Activity activity) {
        this.activity = activity; store = SettingsStore.get(activity);
        positions = activity.getSharedPreferences("seraph_shopfix_ui", Activity.MODE_PRIVATE);
        root = new FrameLayout(activity); root.setClipChildren(false); root.setClickable(false);
        ((ViewGroup) activity.getWindow().getDecorView()).addView(root, new ViewGroup.LayoutParams(-1, -1));
        root.addOnLayoutChangeListener((v,l,t,r,b,ol,ot,or,ob) -> fitViews());
        root.getViewTreeObserver().addOnGlobalLayoutListener(layout);
    }
    static void observeTouch(Activity activity, MotionEvent event) {
        GamePanel instance = current;
        if (instance == null || instance.activity != activity || instance.detached) return;
        instance.observeTouch(event);
    }
    private void observeTouch(MotionEvent event) {
        if (event.getActionMasked() != MotionEvent.ACTION_UP) return;
        float edge = dp(96);
        if (event.getX() > edge || event.getY() > edge) {
            rapidTapCount = 0;
            rapidTapStart = 0;
            return;
        }
        long now = SystemClock.uptimeMillis();
        if (rapidTapStart == 0 || now - rapidTapStart > 650) {
            rapidTapStart = now;
            rapidTapCount = 1;
        } else {
            rapidTapCount++;
        }
        if (rapidTapCount >= 3) {
            rapidTapCount = 0;
            rapidTapStart = 0;
            if (panel == null) open();
        }
    }
    private int dp(float value) { return Math.round(value * activity.getResources().getDisplayMetrics().density); }
    private TextView text(String value, int size) {
        TextView result = new TextView(activity); result.setText(value); result.setTextColor(0xffe9e9e9); result.setTextSize(size); return result;
    }
    private GradientDrawable background(int color, int radius, int stroke) {
        GradientDrawable result = new GradientDrawable(); result.setColor(color); result.setCornerRadius(dp(radius)); result.setStroke(dp(1), stroke); return result;
    }
    private LinearLayout vertical() { LinearLayout result = new LinearLayout(activity); result.setOrientation(LinearLayout.VERTICAL); return result; }
    private void toggle() { if (panel == null) open(); else close(); }
    private void open() {
        SettingsStore.Settings saved = store.read();
        panel = new FrameLayout(activity); panel.setBackground(background(0xf52b2b2b, 5, 0xff666666)); panel.setClickable(true);
        root.addView(panel, new FrameLayout.LayoutParams(dp(520), dp(480)));
        LinearLayout outer = vertical(); panel.addView(outer, new FrameLayout.LayoutParams(-1, -1));
        LinearLayout header = new LinearLayout(activity); header.setGravity(Gravity.CENTER_VERTICAL); header.setPadding(dp(12), dp(4), dp(5), dp(4));
        header.setBackgroundColor(0xff3d3d3d);
        title = text("ShopFix", 15); title.setTypeface(Typeface.DEFAULT_BOLD); header.addView(title, new LinearLayout.LayoutParams(0, dp(32), 1));
        Button exit = button("×"); header.addView(exit, new LinearLayout.LayoutParams(dp(42), dp(34))); exit.setOnClickListener(v -> close());
        outer.addView(header); drag(header, panel, "panel", null);
        ScrollView scroll = new ScrollView(activity); scroll.setFillViewport(false); outer.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
        LinearLayout body = vertical(); body.setPadding(dp(12), dp(8), dp(12), dp(12)); scroll.addView(body);
        status = text("正在读取本机排期…", 12); status.setPadding(0, 0, 0, dp(7)); body.addView(status);
        enabled = new CheckBox(activity); enabled.setText("启用本地排期修复"); enabled.setTextColor(0xffeeeeee); enabled.setTextSize(13); enabled.setChecked(saved.enabled); body.addView(enabled);
        for (int i = 0; i < 5; i++) {
            LinearLayout line = new LinearLayout(activity); line.setGravity(Gravity.CENTER_VERTICAL);
            switches[i] = new CheckBox(activity); switches[i].setText(ScopeParser.NAMES[i]); switches[i].setTextSize(12); switches[i].setTextColor(0xffeeeeee); switches[i].setChecked(saved.group(i));
            line.addView(switches[i], new LinearLayout.LayoutParams(0, dp(40), 1)); rows[i] = text("等待读取", 11); rows[i].setGravity(Gravity.RIGHT);
            line.addView(rows[i], new LinearLayout.LayoutParams(0, -2, 1)); body.addView(line);
        }
        TextView local = text("本地服务", 12); local.setPadding(0, dp(9), 0, dp(4)); body.addView(local);
        origin = input(saved.origin, false); body.addView(origin, new LinearLayout.LayoutParams(-1, dp(42)));
        TextView credential = text("管理凭据", 12); credential.setPadding(0, dp(8), 0, dp(4)); body.addView(credential);
        token = input(saved.token, true); body.addView(token, new LinearLayout.LayoutParams(-1, dp(42)));
        Button apply = button("保存并同步"); LinearLayout.LayoutParams applyParams = new LinearLayout.LayoutParams(-1, dp(40)); applyParams.topMargin = dp(12); body.addView(apply, applyParams);
        apply.setOnClickListener(v -> save());
        TextView footer = text("卡池、礼包、活动与兑换排期修复。", 11); footer.setTextColor(0xffaaaaaa); footer.setPadding(0, dp(9), 0, 0); body.addView(footer);
        sizePanel(); root.post(() -> place(panel, "panel", 0.5f, 0.5f));
        updateStatus(); handler.removeCallbacks(refresh); handler.postDelayed(refresh, 1500);
        XposedBridge.log("SeraphShopFix: panel opened; runtime=" + NativeController.status());
    }
    private Button button(String label) {
        Button button = new Button(activity); button.setText(label); button.setTextSize(12); button.setTextColor(0xfff2f2f2); button.setAllCaps(false);
        button.setMinHeight(0); button.setMinimumHeight(0); button.setMinWidth(0); button.setPadding(dp(8), 0, dp(8), 0); button.setBackground(background(0xff4b4b4b, 3, 0xff777777)); return button;
    }
    private EditText input(String value, boolean password) {
        EditText input = new EditText(activity); input.setSingleLine(true); input.setTextSize(12); input.setTextColor(0xffeeeeee); input.setPadding(dp(8), 0, dp(8), 0);
        input.setInputType(InputType.TYPE_CLASS_TEXT | (password ? InputType.TYPE_TEXT_VARIATION_PASSWORD : InputType.TYPE_TEXT_VARIATION_URI));
        input.setBackground(background(0xff202020, 2, 0xff666666)); input.setText(value); return input;
    }
    private void save() {
        try {
            boolean[] groups = new boolean[5]; for (int i = 0; i < 5; i++) groups[i] = switches[i].isChecked();
            store.save(new SettingsStore.Settings(origin.getText().toString().trim(), token.getText().toString().trim(), enabled.isChecked(), groups));
            ScopeWorker.start(store).refresh(); status.setText("已保存，正在同步本机排期…");
            XposedBridge.log("SeraphShopFix: settings applied; runtime=" + NativeController.status());
        } catch (Throwable error) { status.setText(error instanceof IllegalArgumentException ? error.getMessage() : "保存失败，原设置已恢复"); }
    }
    private void updateStatus() {
        if (status == null || panel == null) return;
        try {
            Map<String, Object> runtime = Json.parse(NativeController.status());
            String version = Json.text(runtime, "moduleVersion");
            title.setText(version.isEmpty() ? "ShopFix" : "ShopFix  ·  " + version);
            List<Object> subscriptionHooks = Json.array(runtime.get("subscriptionHooks"));
            long subscriptionHits = 0, subscriptionFallbacks = 0;
            boolean subscriptionHookInstalled = false;
            for (Object value : subscriptionHooks) {
                Map<String, Object> hook = Json.object(value);
                subscriptionHookInstalled |= Json.flag(hook, "installed");
                subscriptionHits += Json.num(hook, "hits");
                subscriptionFallbacks += Json.num(hook, "fallbacks");
            }
            status.setText(Json.text(runtime, "phase") + "\n" + ScopeWorker.start(store).state()
                    + "\n订阅存档钩子 " + (subscriptionHookInstalled ? "已安装" : "未就绪")
                    + " · 读取 " + subscriptionHits + " 次 · 数字键回退 " + subscriptionFallbacks + " 次");
            List<Object> groups = Json.array(runtime.get("groups"));
            for (int i = 0; i < Math.min(groups.size(), rows.length); i++) {
                Map<String, Object> group = Json.object(groups.get(i));
                rows[i].setText(!Json.flag(group, "available") ? "接口未就绪" : !Json.flag(group, "fresh") ? "等待排期" : Json.num(group, "count") + " 项 · 已调整 " + Json.num(group, "changes"));
            }
        } catch (Throwable error) { status.setText("暂时无法读取状态"); }
    }
    private void sizePanel() {
        if (panel == null || root.getWidth() <= 0 || root.getHeight() <= 0) return;
        Rect bounds = bounds();
        int margin = Math.min(dp(8), Math.min(bounds.width(), bounds.height()) / 8);
        FrameLayout.LayoutParams params = (FrameLayout.LayoutParams) panel.getLayoutParams();
        int width = Math.max(1, Math.min(dp(520), bounds.width() - margin * 2));
        int height = Math.max(1, Math.min(dp(490), bounds.height() - margin * 2));
        if (params.width != width || params.height != height) { params.width = width; params.height = height; panel.setLayoutParams(params); }
    }
    private Rect bounds() {
        Rect result = new Rect(0, 0, root.getWidth(), root.getHeight());
        if (result.isEmpty()) return result;
        Rect visible = new Rect(); root.getWindowVisibleDisplayFrame(visible);
        int[] location = new int[2]; root.getLocationOnScreen(location); visible.offset(-location[0], -location[1]);
        if (!visible.isEmpty() && Rect.intersects(result, visible)) result.intersect(visible);
        if (Build.VERSION.SDK_INT >= 30) {
            WindowInsets insets = root.getRootWindowInsets();
            if (insets != null) {
                android.graphics.Insets edges = insets.getInsets(WindowInsets.Type.systemBars() | WindowInsets.Type.displayCutout() | WindowInsets.Type.ime());
                Rect safe = new Rect(edges.left, edges.top, root.getWidth() - edges.right, root.getHeight() - edges.bottom);
                if (!safe.isEmpty() && Rect.intersects(result, safe)) result.intersect(safe);
            }
        }
        return result;
    }
    private void fitViews() { if (!detached && panel != null) sizePanel(); }
    private void close() {
        handler.removeCallbacks(refresh); if (panel != null) { persist(panel, "panel"); root.removeView(panel); panel = null; } status = null;
    }
    private void remove() {
        detached = true; close();
        if (root.getViewTreeObserver().isAlive()) root.getViewTreeObserver().removeOnGlobalLayoutListener(layout);
        if (root.getParent() instanceof ViewGroup) ((ViewGroup) root.getParent()).removeView(root);
    }
    private void place(View view, String key, float x, float y) {
        if (view == null || detached) return;
        Rect bounds = bounds();
        FrameLayout.LayoutParams params = (FrameLayout.LayoutParams) view.getLayoutParams();
        params.leftMargin = bounds.left + Math.round(Math.max(0, bounds.width() - params.width) * positions.getFloat(key + "X", x));
        params.topMargin = bounds.top + Math.round(Math.max(0, bounds.height() - params.height) * positions.getFloat(key + "Y", y)); view.setLayoutParams(params); clamp(view);
    }
    private void clamp(View view) {
        Rect bounds = bounds();
        FrameLayout.LayoutParams params = (FrameLayout.LayoutParams) view.getLayoutParams();
        int left = Math.max(bounds.left, Math.min(params.leftMargin, Math.max(bounds.left, bounds.right - params.width)));
        int top = Math.max(bounds.top, Math.min(params.topMargin, Math.max(bounds.top, bounds.bottom - params.height)));
        if (left != params.leftMargin || top != params.topMargin) { params.leftMargin = left; params.topMargin = top; view.setLayoutParams(params); }
    }
    private void persist(View view, String key) {
        if (view == null || root.getWidth() <= 0 || root.getHeight() <= 0) return;
        Rect bounds = bounds();
        FrameLayout.LayoutParams params = (FrameLayout.LayoutParams) view.getLayoutParams();
        positions.edit().putFloat(key + "X", Math.max(0f, Math.min(1f, (float) (params.leftMargin - bounds.left) / Math.max(1, bounds.width() - params.width))))
            .putFloat(key + "Y", Math.max(0f, Math.min(1f, (float) (params.topMargin - bounds.top) / Math.max(1, bounds.height() - params.height)))).apply();
    }
    private void drag(View handle, View moving, String key, Runnable click) {
        handle.setOnTouchListener(new View.OnTouchListener() {
            float downX, downY; int left, top; boolean moved;
            @Override public boolean onTouch(View view, MotionEvent event) {
                FrameLayout.LayoutParams params = (FrameLayout.LayoutParams) moving.getLayoutParams();
                if (event.getActionMasked() == MotionEvent.ACTION_DOWN) { downX = event.getRawX(); downY = event.getRawY(); left = params.leftMargin; top = params.topMargin; moved = false; return true; }
                if (event.getActionMasked() == MotionEvent.ACTION_MOVE) {
                    float dx = event.getRawX() - downX, dy = event.getRawY() - downY; if (Math.abs(dx) + Math.abs(dy) > dp(5)) moved = true;
                    if (moved) { params.leftMargin = left + Math.round(dx); params.topMargin = top + Math.round(dy); moving.setLayoutParams(params); clamp(moving); } return true;
                }
                if (event.getActionMasked() == MotionEvent.ACTION_UP) { persist(moving, key); if (!moved && click != null) click.run(); return true; }
                return event.getActionMasked() == MotionEvent.ACTION_CANCEL;
            }
        });
    }
}
