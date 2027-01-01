package org.seraph.offlinehelper;

import android.app.Activity;
import android.content.Context;
import android.content.res.ColorStateList;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Rect;
import android.graphics.drawable.GradientDrawable;
import android.graphics.drawable.StateListDrawable;
import android.os.Build;
import android.os.Handler;
import android.os.Looper;
import android.text.Editable;
import android.text.InputFilter;
import android.text.InputType;
import android.text.TextUtils;
import android.text.TextWatcher;
import android.view.Gravity;
import android.view.MotionEvent;
import android.view.View;
import android.view.ViewConfiguration;
import android.view.ViewGroup;
import android.view.ViewTreeObserver;
import android.view.WindowInsets;
import android.view.WindowManager;
import android.view.accessibility.AccessibilityNodeInfo;
import android.view.inputmethod.EditorInfo;
import android.view.inputmethod.InputMethodManager;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.FrameLayout;
import android.widget.HorizontalScrollView;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;
import java.lang.ref.WeakReference;
import java.util.ArrayList;
import java.util.Iterator;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.WeakHashMap;
import org.json.JSONArray;
import org.json.JSONObject;
import de.robv.android.xposed.XposedBridge;

/** A bounded, nonmodal editor in the game Activity; no separate window or overlay permission. */
final class GamePanel {
    private static final WeakHashMap<Activity, WeakReference<Overlay>> overlays = new WeakHashMap<>();
    private static PanelEditor session;
    private static final int WHITE = 0xffeeeeee, MUTED = 0xffb8b8b8, GREEN = 0xffb5d5bd;
    private GamePanel() { }

    static void attach(Activity activity) {
        if (activity.isFinishing() || activity.isDestroyed() || !ConfigModel.TARGET.equals(activity.getPackageName())) return;
        WeakReference<Overlay> reference = overlays.get(activity);
        if (reference != null && reference.get() != null) return;
        View decor = activity.getWindow().getDecorView();
        if (!(decor instanceof FrameLayout)) return;
        ConfigStore store = ConfigStore.get(activity);
        if (session == null) session = new PanelEditor(store.snapshot(), store.selectedDeck());
        Overlay overlay = new Overlay(activity, (FrameLayout) decor, store, session);
        overlays.put(activity, new WeakReference<>(overlay));
    }

    static void detach(Activity activity) {
        WeakReference<Overlay> reference = overlays.remove(activity);
        Overlay overlay = reference == null ? null : reference.get();
        if (overlay != null) overlay.dispose();
    }

    private static final class Overlay {
        final Activity activity;
        final FrameLayout root;
        final ConfigStore store;
        final PanelEditor editor;
        final Handler handler = new Handler(Looper.getMainLooper());
        final LinearLayout window, body, table;
        final Orb orb;
        final TextView title, gate, deckLabel, statsLabel, status, message;
        final CheckBox master, dungeon, arcade, arcadeOverride;
        final Button[] modes = new Button[3];
        final TextView[] nameViews = new TextView[6];
        final EditText power, endurance;
        final ViewTreeObserver.OnGlobalLayoutListener layoutListener = this::place;
        final Runnable placement = this::place;
        final Runnable poll = this::refresh;
        boolean binding, disposed, adjusted;
        long seenRevision;
        int originalSoftInputMode;
        float orbX, orbY, panelX, panelY;
        float panelScale = 1f;
        String lastGeometry = "";

        Overlay(Activity activity, FrameLayout root, ConfigStore store, PanelEditor editor) {
            this.activity = activity; this.root = root; this.store = store; this.editor = editor;
            orbX = store.position("orb_x", 1f); orbY = store.position("orb_y", 0.82f);
            panelX = store.position("panel_x", 0f); panelY = store.position("panel_y", 0f);
            seenRevision = store.revision();
            window = column();
            window.setPadding(dp(9), dp(6), dp(9), dp(8));
            window.setBackground(box(0xe6202020, 0xff666666));
            window.setElevation(dp(10));
            window.setPivotX(0f); window.setPivotY(0f);
            window.setClickable(true);
            window.setFocusableInTouchMode(true);
            window.setVisibility(View.GONE);
            root.addView(window, new FrameLayout.LayoutParams(1, 1, Gravity.TOP | Gravity.LEFT));

            LinearLayout header = line();
            title = label("Seraph 离线辅助", 16, WHITE);
            title.setSingleLine(true); title.setEllipsize(TextUtils.TruncateAt.END);
            title.setContentDescription("Seraph 离线辅助，拖动标题移动面板");
            header.addView(title, new LinearLayout.LayoutParams(0, dp(35), 1));
            title.setOnTouchListener(new Drag(window, "panel", false));
            addButton(header, "关闭", 54, () -> visible(false));
            window.addView(header);

            ScrollView scroll = new ScrollView(activity);
            scroll.setFillViewport(false); scroll.setClipToPadding(false);
            body = column();
            scroll.addView(body, new ScrollView.LayoutParams(-1, -2));
            window.addView(scroll, new LinearLayout.LayoutParams(-1, 0, 1));
            gate = label("等待游戏就绪", 12, MUTED); addText(gate);

            LinearLayout main = scrollingLine();
            master = check("辅助总开关", value -> {
                ConfigModel model = store.snapshot(); model.enabled = value;
                commit(model, model.enabled ? "辅助总开关已开启" : "辅助总开关已关闭，基础属性将在游戏回调中恢复");
            });
            main.addView(master, new LinearLayout.LayoutParams(dp(162), dp(34)));
            main.addView(new View(activity), new LinearLayout.LayoutParams(0, dp(1), 1));
            addButton(main, "停用全部功能并恢复", 177, () -> {
                ConfigModel model = store.snapshot(); model.disableAll();
                commit(model, "已停用全部功能；基础属性将在下一次游戏回调中恢复");
            });

            LinearLayout actions = scrollingLine();
            addButton(actions, "读取所选队伍原值", 159, () -> capture(editor.selectedDeck));
            addButton(actions, "应用属性", 94, () -> {
                ConfigModel model = editor.attributes(store.snapshot(), editor.selectedDeck);
                long count = model.rows.stream().filter(row -> row.deck == editor.selectedDeck && row.enabled).count();
                commit(model, "已保存" + PanelEditor.deckLabel(editor.selectedDeck) + "的 " + count + " 个战型属性");
            });
            addButton(actions, "关闭属性修改", 126, () -> {
                ConfigModel model = store.snapshot(); model.stats = false;
                commit(model, "属性修改已关闭，基础属性将在游戏回调中恢复");
            });
            statsLabel = label("", 12, MUTED);
            actions.addView(statsLabel, new LinearLayout.LayoutParams(dp(205), dp(34)));

            LinearLayout teams = scrollingLine();
            addButton(teams, "上一队", 70, () -> deck(editor.stepDeck(-1)));
            deckLabel = label("", 13, WHITE);
            teams.addView(deckLabel, new LinearLayout.LayoutParams(dp(202), dp(34)));
            addButton(teams, "下一队", 70, () -> deck(editor.stepDeck(1)));
            addButton(teams, "读取全部队伍原值", 168, () -> capture(ConfigModel.CAPTURE_ALL));
            addText(label("读取 → 编辑 → 勾选 → 应用，仅作用于所选队伍；切换编辑目标不会切换游戏编组。", 11, MUTED));

            HorizontalScrollView tableScroll = new HorizontalScrollView(activity);
            tableScroll.setFillViewport(true);
            tableScroll.setHorizontalScrollBarEnabled(true);
            table = column();
            tableScroll.addView(table, new HorizontalScrollView.LayoutParams(-2, -2));
            body.addView(tableScroll, new LinearLayout.LayoutParams(-1, -2));
            addText(label("DP / HP：1–10000000；其他属性：0–1000000。保留已受伤比例，不会自动复活。", 11, MUTED));

            LinearLayout sp = scrollingLine();
            sp.addView(label("SP：", 13, WHITE), new LinearLayout.LayoutParams(dp(43), dp(34)));
            String[] modeLabels = {"关闭", "技能 SP 零消耗", "开局 SP 99"};
            int[] modeWidths = {66, 142, 119};
            for (int i = 0; i < modes.length; i++) {
                final int selected = i;
                modes[i] = addButton(sp, modeLabels[i], modeWidths[i], () -> {
                    ConfigModel model = store.snapshot(); model.sp = selected;
                    commit(model, modeLabels[selected] + " 已保存");
                });
            }
            LinearLayout dungeonLine = scrollingLine();
            dungeon = check("迷宫体力保持 100", value -> {
                ConfigModel model = store.snapshot(); model.dungeon = value;
                commit(model, model.dungeon ? "迷宫体力保持 100 已开启" : "迷宫体力辅助已关闭");
            });
            dungeonLine.addView(dungeon, new LinearLayout.LayoutParams(dp(224), dp(34)));
            dungeonLine.addView(label("普通迷宫", 11, MUTED));

            LinearLayout arcadeLine = scrollingLine();
            arcade = check("力气 / 耐久突破 999", value -> {
                ConfigModel model = store.snapshot(); model.arcade = value;
                commit(model, model.arcade ? "模拟战属性突破上限已开启" : "模拟战属性突破上限已关闭");
            });
            arcadeLine.addView(arcade, new LinearLayout.LayoutParams(dp(251), dp(34)));
            arcadeLine.addView(label("技术模拟战", 11, MUTED));

            LinearLayout battle = scrollingLine();
            arcadeOverride = check("指定力气和耐久", value -> {
                ConfigModel model = store.snapshot(); model.arcadeOverride = value;
                commit(model, model.arcadeOverride ? "指定力气和耐久已开启" : "指定力气和耐久已关闭");
            });
            battle.addView(arcadeOverride, new LinearLayout.LayoutParams(dp(194), dp(34)));
            battle.addView(label("力气", 13, WHITE), new LinearLayout.LayoutParams(dp(38), dp(34)));
            power = number(editor.power, text -> { editor.power = text; editor.dirty = true; });
            battle.addView(power, fieldLayout(83));
            battle.addView(label("耐久", 13, WHITE), new LinearLayout.LayoutParams(dp(38), dp(34)));
            endurance = number(editor.endurance, text -> { editor.endurance = text; editor.dirty = true; });
            battle.addView(endurance, fieldLayout(83));
            addButton(battle, "应用战局数值", 123, () -> {
                ConfigModel model = editor.arcade(store.snapshot());
                commit(model, "已指定战局力气 " + model.power + "、耐久 " + model.endurance);
                hideKeyboard();
            });
            battle.addView(label("需同时启用突破上限", 11, MUTED), new LinearLayout.LayoutParams(dp(157), dp(34)));
            status = label("", 11, MUTED); addText(status);
            message = label(store.status(), 12, GREEN); addText(message);

            orb = new Orb(activity);
            orb.setElevation(dp(12));
            orb.setOnClickListener(view -> visible(!editor.visible));
            orb.setOnTouchListener(new Drag(orb, "orb", true));
            root.addView(orb, new FrameLayout.LayoutParams(dp(44), dp(44), Gravity.TOP | Gravity.LEFT));
            root.getViewTreeObserver().addOnGlobalLayoutListener(layoutListener);
            renderRows();
            controls();
            root.post(placement);
            if (editor.visible) visible(true);
            else if (editor.pendingCapture != 0) handler.post(poll);
        }

        void visible(boolean show) {
            if (disposed) return;
            editor.visible = show;
            orb.setSelected(show); orb.invalidate();
            if (show) {
                if (!adjusted) {
                    originalSoftInputMode = activity.getWindow().getAttributes().softInputMode;
                    activity.getWindow().setSoftInputMode((originalSoftInputMode & ~WindowManager.LayoutParams.SOFT_INPUT_MASK_ADJUST)
                        | WindowManager.LayoutParams.SOFT_INPUT_ADJUST_RESIZE);
                    adjusted = true;
                }
                window.setVisibility(View.VISIBLE);
                window.requestFocus();
                place();
                logRuntime();
            } else {
                window.setVisibility(View.GONE);
                hideKeyboard();
                restoreWindow();
                window.clearFocus();
                View content = root.findViewById(android.R.id.content);
                if (content instanceof ViewGroup && ((ViewGroup) content).getChildCount() > 0)
                    ((ViewGroup) content).getChildAt(0).requestFocus();
            }
            handler.removeCallbacks(poll);
            if (show || editor.pendingCapture != 0) handler.post(poll);
        }

        void deck(int selected) {
            editor.selectedDeck = selected; store.selectDeck(selected);
            hideKeyboard(); renderRows();
        }

        void renderRows() {
            binding = true;
            try {
                table.removeAllViews();
                deckLabel.setText(editor.deckDescription());
                LinearLayout heading = line();
                heading.addView(label("启用 / 风格", 12, WHITE), new LinearLayout.LayoutParams(dp(174), dp(29)));
                for (String attribute : PanelEditor.ATTRIBUTES)
                    heading.addView(label(attribute, 12, WHITE), new LinearLayout.LayoutParams(dp(74), dp(29)));
                table.addView(heading);
                PanelEditor.RowDraft[] rows = editor.rows(store.snapshot(), editor.selectedDeck);
                for (int i = 0; i < rows.length; i++) {
                    final PanelEditor.RowDraft draft = rows[i];
                    LinearLayout line = line();
                    CheckBox checked = check("", value -> { });
                    checked.setChecked(draft.enabled); checked.setEnabled(draft.id > 0);
                    checked.setOnCheckedChangeListener((view, value) -> {
                        if (!binding) { draft.enabled = value; editor.dirty = true; }
                    });
                    line.addView(checked, new LinearLayout.LayoutParams(dp(32), dp(35)));
                    TextView name = label(editor.rowLabel(store.snapshot(), i), 11, draft.id == 0 ? MUTED : WHITE);
                    nameViews[i] = name;
                    name.setSingleLine(false); name.setMinHeight(dp(35));
                    name.setTooltipText(name.getText()); name.setContentDescription(name.getText());
                    line.addView(name, new LinearLayout.LayoutParams(dp(142), -2));
                    for (int c = 0; c < 8; c++) {
                        final int column = c;
                        EditText input = number(draft.values[c], text -> { draft.values[column] = text; editor.dirty = true; });
                        input.setEnabled(draft.id > 0); input.setAlpha(draft.id == 0 ? 0.42f : 1f);
                        input.setContentDescription(PanelEditor.deckLabel(editor.selectedDeck) + " 第 " + (i + 1) + " 人 " + PanelEditor.ATTRIBUTES[c]);
                        line.addView(input, fieldLayout(70));
                    }
                    table.addView(line);
                }
            } finally { binding = false; }
        }

        void controls() {
            binding = true;
            try {
                ConfigModel model = store.snapshot();
                master.setChecked(model.enabled); dungeon.setChecked(model.dungeon);
                arcade.setChecked(model.arcade); arcadeOverride.setChecked(model.arcadeOverride);
                for (int i = 0; i < modes.length; i++) modes[i].setSelected(model.sp == i);
                long count = model.rows.stream().filter(row -> row.enabled).count();
                statsLabel.setText(model.stats ? "属性修改中：" + count + " 个风格" : "属性修改已关闭");
            } finally { binding = false; }
        }

        void commit(ConfigModel model, String text) {
            try {
                store.save(model);
                seenRevision = store.revision();
                controls(); message.setText(text);
                XposedBridge.log("SeraphOfflineHelper: in-game settings saved; deck=" + editor.selectedDeck);
                logRuntime();
                handler.removeCallbacks(poll); handler.post(poll);
            } catch (RuntimeException error) {
                controls(); throw error;
            }
        }

        void capture(int deck) {
            NativeController.requestCapture(deck);
            try {
                JSONObject snapshot = new JSONObject(NativeController.status());
                editor.pendingCapture = snapshot.getLong("captureSequence");
                if (editor.pendingCapture == 0) throw new IllegalArgumentException("读取请求未就绪");
                message.setText(deck == ConfigModel.CAPTURE_ALL ? "已请求读取全部队伍；请返回游戏触发正常读取"
                    : "已请求读取" + PanelEditor.deckLabel(deck) + "；请返回游戏打开该队伍");
                handler.removeCallbacks(poll); handler.post(poll);
            } catch (Exception error) { throw new IllegalStateException("请求队伍原值失败", error); }
        }

        void refresh() {
            if (disposed || activity.isFinishing()) return;
            try {
                if (seenRevision != store.revision()) {
                    editor.reloadIfClean(store.snapshot()); seenRevision = store.revision();
                    controls();
                    if (!editor.dirty) {
                        binding = true;
                        power.setText(editor.power); endurance.setText(editor.endurance);
                        binding = false; renderRows();
                    }
                }
                JSONObject snapshot = new JSONObject(NativeController.status());
                JSONArray catalog = snapshot.optJSONArray("decks");
                Map<Integer, String> observedDecks = new LinkedHashMap<>();
                if (catalog != null) for (int i = 0; i < catalog.length(); i++) {
                    JSONObject item = catalog.getJSONObject(i);
                    int deck = item.getInt("index");
                    observedDecks.put(deck, item.optString("name", PanelEditor.deckLabel(deck)));
                }
                if (editor.updateDecks(observedDecks, store.snapshot())) deckLabel.setText(editor.deckDescription());
                JSONObject names = snapshot.optJSONObject("styleNames");
                Map<Long, String> observedNames = new LinkedHashMap<>();
                if (names != null) for (Iterator<String> keys = names.keys(); keys.hasNext();) {
                    String key = keys.next(); observedNames.put(Long.parseLong(key), names.getString(key));
                }
                if (editor.updateNames(observedNames)) for (int i = 0; i < nameViews.length; i++) {
                    TextView name = nameViews[i]; if (name == null) continue;
                    name.setText(editor.rowLabel(store.snapshot(), i));
                    name.setTooltipText(name.getText()); name.setContentDescription(name.getText());
                }
                renderStatus(snapshot);
                if (editor.pendingCapture != 0 && snapshot.optLong("captureSequence") == editor.pendingCapture) {
                    if (snapshot.optBoolean("capturePending")) message.setText(snapshot.optString("capture"));
                    else {
                        JSONArray decks = snapshot.optJSONArray("captureDecks");
                        List<ConfigModel> values = new ArrayList<>();
                        if (decks != null) for (int i = 0; i < decks.length(); i++) {
                            int deck = decks.getInt(i);
                            ConfigModel captured = ConfigModel.decode(NativeController.captured(deck));
                            for (ConfigModel.Row row : captured.rows)
                                if (row.deck != deck) throw new IllegalArgumentException("读取的编组不匹配");
                            values.add(captured);
                        }
                        editor.pendingCapture = 0;
                        if (!values.isEmpty()) {
                            editor.importCaptures(values); renderRows();
                            message.setText("已载入 " + values.size() + " 个编组原值；编辑、勾选后点击“应用属性”");
                        } else message.setText(snapshot.optString("capture", "此队伍没有可读取的角色"));
                        logRuntime();
                    }
                }
            } catch (Exception error) {
                editor.pendingCapture = 0; binding = false;
                message.setText("面板读取失败：" + error.getMessage());
                XposedBridge.log("SeraphOfflineHelper: panel refresh failed: " + error);
            }
            if (editor.visible || editor.pendingCapture != 0) handler.postDelayed(poll, 750);
        }

        void renderStatus(JSONObject snapshot) {
            ConfigModel model = store.snapshot();
            title.setText("Seraph 离线辅助 " + snapshot.optString("moduleVersion"));
            String origin = ConfigModel.localOrigin(snapshot.optString("origin"));
            boolean local = !origin.isEmpty() && origin.equals(ConfigModel.localOrigin(model.origin));
            if (snapshot.optBoolean("paused")) gate.setText("本次辅助已暂停");
            else if (!snapshot.optBoolean("initialized")) gate.setText("等待游戏初始化");
            else if (!local) gate.setText("等待本地服务连接");
            else gate.setText("本地服务已连接 · 辅助总开关" + (model.enabled ? "已开启" : "已关闭")
                + " · " + snapshot.optInt("players") + " 名战斗角色");
            JSONArray features = snapshot.optJSONArray("features");
            String[] names = {"属性", "SP", "迷宫", "模拟战"};
            StringBuilder text = new StringBuilder();
            for (int i = 0; i < names.length; i++) {
                if (i > 0) text.append("    ·    ");
                JSONObject feature = features == null ? null : features.optJSONObject(i + 1);
                text.append(names[i]).append("：").append(feature != null && feature.optBoolean("available") ? "可用" : "未就绪");
            }
            JSONObject battle = snapshot.optJSONObject("battle");
            JSONArray players = battle == null || !battle.optBoolean("active") ? null : battle.optJSONArray("players");
            if (players != null && players.length() > 0) {
                int synced = 0, team = 0;
                for (int i = 0; i < players.length(); i++) {
                    JSONObject player = players.optJSONObject(i);
                    if (player == null) continue;
                    if (player.optBoolean("teamApplied")) team++;
                    JSONArray values = player.optJSONArray("values");
                    if (!player.optBoolean("arcadeApplied") || values == null || values.length() != 8) continue;
                    if (values.optInt(2) == model.power && values.optInt(3) == model.power && values.optInt(6) == model.power
                        && values.optInt(4) == model.endurance && values.optInt(5) == model.endurance && values.optInt(7) == model.endurance) synced++;
                }
                text.append("\n当前战斗：").append(players.length()).append(" 人");
                if (team > 0) text.append(" · 队伍属性 ").append(team).append(" 人");
                if (model.arcade && model.arcadeOverride)
                    text.append(" · 指定力气 / 耐久已同步 ").append(synced).append(" 人（").append(model.power).append(" / ").append(model.endurance).append("）");
            }
            status.setText(text);
        }

        Rect bounds() {
            Rect result = new Rect(0, 0, root.getWidth(), root.getHeight());
            if (result.isEmpty()) return result;
            Rect visible = new Rect(); root.getWindowVisibleDisplayFrame(visible);
            int[] location = new int[2]; root.getLocationOnScreen(location);
            visible.offset(-location[0], -location[1]);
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

        void place() {
            if (disposed) return;
            Rect bounds = bounds(); if (bounds.isEmpty()) return;
            int margin = Math.min(dp(8), Math.min(bounds.width(), bounds.height()) / 8);
            int availableWidth = bounds.width() - margin * 2, availableHeight = bounds.height() - margin * 2;
            float fit = Math.min(1f, Math.min(availableWidth / (float) dp(824), availableHeight / (float) dp(594)));
            // Scale the whole Steam-style layout. Tiny/freeform windows retain
            // a readable minimum scale and scroll their narrower viewport.
            panelScale = Math.max(0.55f, fit);
            int width = Math.min(dp(824), Math.max(1, (int) (availableWidth / panelScale)));
            int height = Math.min(dp(594), Math.max(1, (int) (availableHeight / panelScale)));
            size(window, width, height);
            window.setScaleX(panelScale); window.setScaleY(panelScale);
            window.setX(bounds.left + margin + panelX * Math.max(0, availableWidth - width * panelScale));
            window.setY(bounds.top + margin + panelY * Math.max(0, availableHeight - height * panelScale));
            int diameter = Math.min(dp(44), Math.min(bounds.width(), bounds.height()));
            size(orb, diameter, diameter);
            orb.setX(bounds.left + orbX * Math.max(0, bounds.width() - diameter));
            orb.setY(bounds.top + orbY * Math.max(0, bounds.height() - diameter));
            if (editor.visible) logGeometry();
        }

        Rect movementBounds(View target) {
            Rect bounds = bounds();
            if (target == window) {
                int margin = Math.min(dp(8), Math.min(bounds.width(), bounds.height()) / 8);
                bounds.inset(margin, margin);
            }
            return bounds;
        }

        void size(View view, int width, int height) {
            FrameLayout.LayoutParams layout = (FrameLayout.LayoutParams) view.getLayoutParams();
            if (layout.width == width && layout.height == height) return;
            layout.width = width; layout.height = height; view.setLayoutParams(layout);
        }

        final class Drag implements View.OnTouchListener {
            final View target;
            final String key;
            final boolean clickable;
            float startX, startY, left, top;
            boolean moved;
            Drag(View target, String key, boolean clickable) { this.target = target; this.key = key; this.clickable = clickable; }
            @Override public boolean onTouch(View view, MotionEvent event) {
                int action = event.getActionMasked();
                if (action == MotionEvent.ACTION_DOWN) {
                    startX = event.getRawX(); startY = event.getRawY(); left = target.getX(); top = target.getY(); moved = false;
                    root.requestDisallowInterceptTouchEvent(true);
                    if (target == orb) orb.setAlpha(1f);
                    return true;
                }
                if (action == MotionEvent.ACTION_MOVE) {
                    if (event.getPointerCount() > 1) { moved = true; return true; }
                    float dx = event.getRawX() - startX, dy = event.getRawY() - startY;
                    int slop = ViewConfiguration.get(activity).getScaledTouchSlop();
                    if (dx * dx + dy * dy > slop * slop) moved = true;
                    if (moved) {
                        Rect bounds = movementBounds(target);
                        target.setX(Math.max(bounds.left, Math.min(Math.max(bounds.left, bounds.right - target.getWidth() * target.getScaleX()), left + dx)));
                        target.setY(Math.max(bounds.top, Math.min(Math.max(bounds.top, bounds.bottom - target.getHeight() * target.getScaleY()), top + dy)));
                    }
                    return true;
                }
                if (action == MotionEvent.ACTION_UP || action == MotionEvent.ACTION_CANCEL) {
                    root.requestDisallowInterceptTouchEvent(false);
                    if (target == orb) orb.setAlpha(0.78f);
                    if (action == MotionEvent.ACTION_UP) {
                        if (moved) {
                            Rect bounds = movementBounds(target);
                            float x = Math.max(0f, Math.min(1f, (target.getX() - bounds.left) / Math.max(1f, bounds.width() - target.getWidth() * target.getScaleX())));
                            float y = Math.max(0f, Math.min(1f, (target.getY() - bounds.top) / Math.max(1f, bounds.height() - target.getHeight() * target.getScaleY())));
                            if (target == orb) { orbX = x; orbY = y; } else { panelX = x; panelY = y; }
                            store.position(key, x, y);
                            logGeometry();
                        } else if (clickable) view.performClick();
                    }
                    return true;
                }
                return true;
            }
        }

        void dispose() {
            if (disposed) return;
            disposed = true;
            handler.removeCallbacksAndMessages(null); root.removeCallbacks(placement);
            if (root.getViewTreeObserver().isAlive()) root.getViewTreeObserver().removeOnGlobalLayoutListener(layoutListener);
            hideKeyboard(); restoreWindow();
            root.removeView(window); root.removeView(orb);
        }

        void restoreWindow() {
            if (adjusted) { activity.getWindow().setSoftInputMode(originalSoftInputMode); adjusted = false; }
        }
        void hideKeyboard() {
            InputMethodManager keyboard = (InputMethodManager) activity.getSystemService(Context.INPUT_METHOD_SERVICE);
            if (keyboard != null) keyboard.hideSoftInputFromWindow(window.getWindowToken(), 0);
        }
        void logRuntime() {
            XposedBridge.log("SeraphOfflineHelper: preferences=" + store.status());
            XposedBridge.log("SeraphOfflineHelper: runtime=" + NativeController.status());
        }
        void logGeometry() {
            if (disposed) return;
            try {
                Rect bounds = bounds();
                JSONObject data = new JSONObject();
                data.put("root", new JSONArray(new int[] {root.getWidth(), root.getHeight()}));
                data.put("bounds", new JSONArray(new int[] {bounds.left, bounds.top, bounds.right, bounds.bottom}));
                data.put("scale", panelScale);
                FrameLayout.LayoutParams layout = (FrameLayout.LayoutParams) window.getLayoutParams();
                data.put("panel", new JSONArray(new float[] {window.getX(), window.getY(), layout.width * panelScale, layout.height * panelScale}));
                data.put("orb", new JSONArray(new float[] {orb.getX(), orb.getY(), orb.getLayoutParams().width, orb.getLayoutParams().height}));
                data.put("visible", editor.visible);
                String serialized = data.toString();
                if (!serialized.equals(lastGeometry)) {
                    lastGeometry = serialized;
                    XposedBridge.log("SeraphOfflineHelper: panelGeometry=" + serialized);
                }
            } catch (Exception error) { XposedBridge.log("SeraphOfflineHelper: panel geometry unavailable: " + error.getClass().getSimpleName()); }
        }
        void run(Runnable callback) {
            try { callback.run(); }
            catch (RuntimeException error) {
                message.setText(error.getMessage() == null ? "操作未完成" : error.getMessage());
                XposedBridge.log("SeraphOfflineHelper: panel action failed: " + error);
            }
        }
        LinearLayout column() {
            LinearLayout view = new LinearLayout(activity); view.setOrientation(LinearLayout.VERTICAL); return view;
        }
        LinearLayout line() {
            LinearLayout view = new LinearLayout(activity); view.setOrientation(LinearLayout.HORIZONTAL);
            view.setGravity(Gravity.CENTER_VERTICAL); return view;
        }
        LinearLayout scrollingLine() {
            HorizontalScrollView scroll = new HorizontalScrollView(activity);
            scroll.setFillViewport(true); scroll.setHorizontalScrollBarEnabled(false);
            LinearLayout view = line();
            scroll.addView(view, new HorizontalScrollView.LayoutParams(-2, -2));
            LinearLayout.LayoutParams layout = new LinearLayout.LayoutParams(-1, -2); layout.bottomMargin = dp(4);
            body.addView(scroll, layout); return view;
        }
        TextView label(String text, float size, int color) {
            TextView view = new TextView(activity);
            view.setText(text); view.setTextSize(size); view.setTextColor(color);
            view.setGravity(Gravity.CENTER_VERTICAL); view.setIncludeFontPadding(false);
            view.setPadding(dp(3), dp(3), dp(3), dp(3)); return view;
        }
        void addText(TextView view) {
            LinearLayout.LayoutParams layout = new LinearLayout.LayoutParams(-1, -2); layout.bottomMargin = dp(5);
            body.addView(view, layout);
        }
        interface Toggle { void changed(boolean value); }
        CheckBox check(String text, Toggle changed) {
            CheckBox view = new CheckBox(activity);
            view.setText(text); view.setTextSize(13); view.setTextColor(WHITE);
            view.setMinWidth(0); view.setMinHeight(0); view.setMinimumWidth(0); view.setMinimumHeight(0);
            view.setPadding(0, 0, dp(3), 0); view.setBackground(null);
            view.setButtonTintList(new ColorStateList(new int[][] {new int[] {-android.R.attr.state_enabled}, new int[] {android.R.attr.state_checked}, new int[] {}},
                new int[] {0xff666666, GREEN, 0xffb8b8b8}));
            view.setOnCheckedChangeListener((button, value) -> { if (!binding) run(() -> changed.changed(value)); });
            return view;
        }
        Button addButton(LinearLayout parent, String text, int width, Runnable callback) {
            Button button = new Button(activity);
            button.setText(text); button.setTextSize(12); button.setTextColor(WHITE); button.setAllCaps(false);
            button.setMinWidth(0); button.setMinHeight(0); button.setMinimumWidth(0); button.setMinimumHeight(0);
            button.setPadding(dp(5), 0, dp(5), 0); button.setStateListAnimator(null); button.setElevation(0);
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[] {android.R.attr.state_pressed}, box(0xff656565, 0xffaaaaaa));
            background.addState(new int[] {android.R.attr.state_selected}, box(0xff536a59, 0xffb5d5bd));
            background.addState(new int[] {}, box(0xed464646, 0xff777777));
            button.setBackground(background); button.setOnClickListener(view -> run(callback));
            LinearLayout.LayoutParams layout = new LinearLayout.LayoutParams(dp(width), dp(32)); layout.rightMargin = dp(5);
            parent.addView(button, layout); return button;
        }
        interface Input { void changed(String text); }
        EditText number(String value, Input changed) {
            EditText view = new EditText(activity);
            view.setTextSize(12); view.setTextColor(WHITE); view.setSingleLine(true); view.setSelectAllOnFocus(true);
            view.setInputType(InputType.TYPE_CLASS_NUMBER);
            view.setFilters(new InputFilter[] {new InputFilter.LengthFilter(8)});
            view.setImeOptions(EditorInfo.IME_ACTION_DONE | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
            view.setImportantForAutofill(View.IMPORTANT_FOR_AUTOFILL_NO);
            view.setMinHeight(0); view.setMinimumHeight(0); view.setIncludeFontPadding(false);
            view.setPadding(dp(5), 0, dp(5), 0); view.setText(value);
            StateListDrawable background = new StateListDrawable();
            background.addState(new int[] {android.R.attr.state_focused}, box(0xff303030, 0xffdddddd));
            background.addState(new int[] {}, box(0xee242424, 0xff696969));
            view.setBackground(background);
            view.addTextChangedListener(new TextWatcher() {
                @Override public void beforeTextChanged(CharSequence s, int start, int count, int after) { }
                @Override public void onTextChanged(CharSequence s, int start, int before, int count) { if (!binding) changed.changed(s.toString()); }
                @Override public void afterTextChanged(Editable value) { }
            });
            view.setOnEditorActionListener((input, action, event) -> {
                if (action != EditorInfo.IME_ACTION_DONE) return false;
                hideKeyboard(); window.requestFocus(); return true;
            });
            return view;
        }
        LinearLayout.LayoutParams fieldLayout(int width) {
            LinearLayout.LayoutParams layout = new LinearLayout.LayoutParams(dp(width), dp(31));
            layout.rightMargin = dp(4); return layout;
        }
        GradientDrawable box(int fill, int stroke) {
            GradientDrawable background = new GradientDrawable(); background.setColor(fill);
            background.setStroke(Math.max(1, dp(1)), stroke); background.setCornerRadius(dp(1)); return background;
        }
        int dp(int value) { return Math.round(value * activity.getResources().getDisplayMetrics().density); }
    }

    private static final class Orb extends View {
        final Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
        Orb(Context context) {
            super(context);
            setClickable(true); setFocusable(true); setAlpha(0.78f);
            setContentDescription("Seraph 离线辅助，点击打开或关闭，拖动移动悬浮球");
        }
        @Override protected void onDraw(Canvas canvas) {
            super.onDraw(canvas);
            float radius = Math.min(getWidth(), getHeight()) * 0.45f;
            float x = getWidth() / 2f, y = getHeight() / 2f;
            paint.setStyle(Paint.Style.FILL); paint.setColor(0x26202020); canvas.drawCircle(x, y, radius, paint);
            paint.setStyle(Paint.Style.STROKE); paint.setStrokeWidth(Math.max(1f, getResources().getDisplayMetrics().density));
            paint.setColor(isSelected() ? 0xccb5d5bd : 0xaadddddd); canvas.drawCircle(x, y, radius, paint);
            paint.setStyle(Paint.Style.FILL); paint.setColor(0xbbffffff); paint.setTextAlign(Paint.Align.CENTER);
            paint.setTextSize(radius * 0.83f);
            Paint.FontMetrics font = paint.getFontMetrics(); canvas.drawText("S", x, y - (font.ascent + font.descent) / 2f, paint);
        }
        @Override public boolean performClick() { super.performClick(); return true; }
        @Override public void onInitializeAccessibilityNodeInfo(AccessibilityNodeInfo info) {
            super.onInitializeAccessibilityNodeInfo(info); info.setClassName(Button.class.getName());
        }
    }
}
