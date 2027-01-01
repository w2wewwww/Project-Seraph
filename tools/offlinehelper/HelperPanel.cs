using System.Globalization;
using Il2CppInterop.Runtime.Attributes;
using Seraph.OfflineHelper.Core;
using UnityEngine;

namespace Seraph.OfflineHelper;

public sealed class HelperPanel : MonoBehaviour
{
    private bool _visible;
    private float _nextTick;
    private long _externalRevision = -1;
    private float _scale = 1f;
    private readonly string[][] _inputs = Enumerable.Range(0, 6).Select(_ => new string[8]).ToArray();
    private readonly bool[] _rowEnabled = new bool[6];
    private Member[] _editingMembers = Array.Empty<Member>();
    private int _selectedDeckIndex = int.MinValue;
    private string _membershipSignature = "";
    private string _arcadePower = "1500", _arcadeEndurance = "1500";
    private GUIStyle? _normal, _small, _field, _button;
    private Font? _font;
    private GUISkin? _skin;
    private readonly Dictionary<string, GUIContent> _contents = new();
    private readonly Dictionary<int, GUIContent> _fieldContents = new();
    private GameObject? _blocker;
    private RectTransform? _blockerRect;
    private string _dungeonReadout = "", _arcadeReadout = "", _battleReadout = "";
    private static readonly string[] ColumnNames = { "DP", "HP", "力量", "灵巧", "体力", "精神", "智力", "幸运" };
    private const float Width = 1120f, Height = 820f;

    public HelperPanel(IntPtr pointer) : base(pointer) { }

    public void Awake() => SyncInputs();

    public void Update()
    {
        try
        {
            if (Input.GetKeyDown(KeyCode.F8))
            {
                _visible = !_visible;
                if (_visible) { SyncInputs(); EnsureInputBlocker(); }
                _blocker?.SetActive(_visible);
            }
            if (Time.unscaledTime >= _nextTick)
            {
                _nextTick = Time.unscaledTime + 0.25f;
                HelperRuntime.Tick();
                Diagnostics.Tick();
                if (_externalRevision != HelperRuntime.ExternalSettingsRevision) SyncInputs();
                if (_visible)
                {
                    _dungeonReadout = HelperRuntime.DungeonReadout();
                    _arcadeReadout = HelperRuntime.ArcadeReadout();
                    _battleReadout = BattleTracker.Readout();
                }
            }
            if (_visible)
            {
                _scale = Math.Max(0.4f, Math.Min(1f, Math.Min((Screen.width - 40f) / Width, (Screen.height - 40f) / Height)));
                if (_blockerRect is not null)
                {
                    _blockerRect.anchoredPosition = new Vector2(20f, -20f);
                    _blockerRect.sizeDelta = new Vector2(Width * _scale, Height * _scale);
                }
            }
        }
        catch (Exception e) { HelperRuntime.Log.LogWarning("辅助面板更新失败：" + e.Message); }
    }

    public void OnGUI()
    {
        if (!_visible) return;
        var oldMatrix = GUI.matrix;
        var oldSkin = GUI.skin;
        bool oldEnabled = GUI.enabled;
        try
        {
            EnsureStyles();
            GUI.skin = _skin!;
            GUI.matrix = Matrix4x4.TRS(new Vector3(20f, 20f, 0f), Quaternion.identity, new Vector3(_scale, _scale, 1f));
            GUI.Box(new Rect(0, 0, Width, Height), "");
            Label(20, 16, 970, $"Seraph 离线辅助 {OfflineHelperPlugin.HelperVersion}    ·    F8 打开 / 关闭", 26);
            if (Button(1050, 14, 48, "关闭")) Close();
            Label(20, 52, 1070, RuntimeGate.Reason, 26);
            bool master = GUI.Toggle(new Rect(20, 86, 180, 28), HelperRuntime.Settings.Enabled, Content("辅助总开关"), _normal!);
            if (master != HelperRuntime.Settings.Enabled) { HelperRuntime.Settings.Enabled = master; HelperRuntime.Changed(); }
            if (Button(885, 84, 215, "停用全部功能并恢复"))
            {
                HelperRuntime.Settings.DisableAll();
                HelperRuntime.Changed();
                HelperRuntime.Message = "已停用全部功能并恢复战斗基础属性";
            }
            GUI.enabled = RuntimeGate.Allowed && HelperRuntime.GameReady;
            if (Button(20, 126, 220, "读取所选队伍原值")) { if (HelperRuntime.CaptureTeam(_selectedDeckIndex)) SyncInputs(); }
            if (Button(255, 126, 155, "应用属性")) ApplyAttributes();
            if (Button(425, 126, 155, "关闭属性修改"))
            {
                HelperRuntime.Settings.StatsEnabled = false;
                HelperRuntime.Changed();
                HelperRuntime.Message = "已恢复原有战斗基础属性";
            }
            GUI.enabled = oldEnabled;
            Label(600, 126, 500, HelperRuntime.Settings.StatsEnabled ? $"属性修改中：匹配 {HelperRuntime.Bindings.Count} 个风格" : "属性修改已关闭", 32);
            GUI.enabled = RuntimeGate.Allowed && HelperRuntime.GameReady;
            int deckPosition = FindDeckPosition(_selectedDeckIndex);
            if (Button(20, 167, 100, "上一队") && HelperRuntime.Decks.Length > 0)
            {
                int next = deckPosition < 0 ? 0 : (deckPosition + HelperRuntime.Decks.Length - 1) % HelperRuntime.Decks.Length;
                _selectedDeckIndex = HelperRuntime.Decks[next].Index;
                SyncInputs();
            }
            var selectedDeck = deckPosition >= 0 ? HelperRuntime.Decks[deckPosition] : null;
            Label(130, 167, 360, selectedDeck is null ? "等待编组队伍" : $"编辑：{selectedDeck.Name}（{deckPosition + 1}/{HelperRuntime.Decks.Length}）", 28);
            if (Button(500, 167, 100, "下一队") && HelperRuntime.Decks.Length > 0)
            {
                int next = deckPosition < 0 ? 0 : (deckPosition + 1) % HelperRuntime.Decks.Length;
                _selectedDeckIndex = HelperRuntime.Decks[next].Index;
                SyncInputs();
            }
            if (Button(620, 167, 180, "读取全部队伍原值")) { if (HelperRuntime.CaptureAllTeams()) SyncInputs(); }
            GUI.enabled = oldEnabled;
            Label(20, 204, 1080, "切换的是辅助编辑目标，不会切换游戏编组；读取 → 编辑 → 勾选 → 应用，仅作用于所选队伍。", 25, small: true);
            Label(20, 233, 305, "启用 / 风格", 28);
            for (int c = 0; c < 8; c++) Label(350 + c * 92, 233, 86, ColumnNames[c], 28);
            GUI.enabled = RuntimeGate.Allowed && Hooks.Stats.Available;
            for (int row = 0; row < 6; row++)
            {
                float y = 270 + row * 44;
                var member = _editingMembers.FirstOrDefault(x => x.Position == row);
                bool populated = member is not null;
                GUI.enabled = RuntimeGate.Allowed && Hooks.Stats.Available && populated;
                _rowEnabled[row] = GUI.Toggle(new Rect(20, y, 25, 30), _rowEnabled[row], Content(""), _skin!.toggle);
                string name = populated ? member!.Name : "空位置";
                if (name.Length > 28) name = name[..28] + "…";
                Label(50, y, 287, $"{row + 1}. {name}", 32, small: true);
                for (int c = 0; c < 8; c++) _inputs[row][c] = TextField(100 + row * 8 + c, new Rect(350 + c * 92, y, 86, 31), _inputs[row][c] ?? "", 10);
            }
            GUI.enabled = oldEnabled;
            Label(20, 540, 1080, "DP / HP：1–10000000；其他属性：0–1000000。DP / HP 修改保留已受伤比例，不会自动复活。", 23, small: true);
            Label(20, 574, 70, "SP：", 28);
            ModeButton(85, 571, 86, "关闭", SpMode.Off);
            ModeButton(183, 571, 166, "技能 SP 零消耗", SpMode.FreeSkills);
            ModeButton(361, 571, 166, "开局 SP 99", SpMode.Opening99);
            Label(548, 574, 545, _battleReadout, 28, small: true);
            bool dungeon = FeatureToggle(20, 614, 230, HelperRuntime.Settings.Dungeon100, "迷宫体力保持 100", Hooks.Dungeon);
            if (dungeon != HelperRuntime.Settings.Dungeon100) { HelperRuntime.Settings.Dungeon100 = dungeon; HelperRuntime.Changed(); }
            Label(270, 614, 290, _dungeonReadout, 28, small: true);
            Label(580, 614, 510, Hooks.Dungeon.Status, 28, small: true);
            bool arcade = FeatureToggle(20, 654, 265, HelperRuntime.Settings.ArcadeUncapped, "力气 / 耐久突破 999", Hooks.Arcade);
            if (arcade != HelperRuntime.Settings.ArcadeUncapped) { HelperRuntime.Settings.ArcadeUncapped = arcade; HelperRuntime.Changed(); }
            Label(295, 654, 320, _arcadeReadout, 28, small: true);
            Label(640, 654, 450, Hooks.Arcade.Status, 28, small: true);
            bool force = FeatureToggle(20, 694, 215, HelperRuntime.Settings.ArcadeOverride, "指定力气和耐久", Hooks.Arcade);
            if (force != HelperRuntime.Settings.ArcadeOverride) { HelperRuntime.Settings.ArcadeOverride = force; HelperRuntime.Changed(); }
            GUI.enabled = RuntimeGate.Allowed && Hooks.Arcade.Available;
            Label(250, 697, 55, "力气", 28);
            _arcadePower = TextField(200, new Rect(305, 694, 106, 30), _arcadePower, 7);
            Label(432, 697, 55, "耐久", 28);
            _arcadeEndurance = TextField(201, new Rect(487, 694, 106, 30), _arcadeEndurance, 7);
            if (Button(613, 694, 136, "应用战局数值")) ApplyArcade();
            GUI.enabled = oldEnabled;
            Label(766, 694, 330, "指定数值需同时启用突破上限", 30, small: true);
            Label(20, 738, 1080, $"属性：{Hooks.Stats.Status}    ·    编组：{Hooks.Party.Status}    ·    SP：{Hooks.Sp.Status}", 28, small: true);
            Label(20, 772, 1080, HelperRuntime.Message, 36, small: true);
        }
        catch (Exception e)
        {
            HelperRuntime.Message = "面板操作失败：" + e.Message;
            HelperRuntime.Log.LogWarning(HelperRuntime.Message);
        }
        finally { GUI.matrix = oldMatrix; GUI.skin = oldSkin; GUI.enabled = oldEnabled; }
    }

    public void OnDestroy()
    {
        if (_blocker is not null) UnityEngine.Object.Destroy(_blocker);
        if (_font is not null) UnityEngine.Object.Destroy(_font);
        if (_skin is not null) UnityEngine.Object.Destroy(_skin);
    }

    [HideFromIl2Cpp]
    private void EnsureStyles()
    {
        if (_normal is not null) return;
        _font = Font.CreateDynamicFontFromOSFont(new[] { "Microsoft YaHei UI", "Microsoft YaHei", "SimSun" }, 18);
        _skin = UnityEngine.Object.Instantiate(GUI.skin).Cast<GUISkin>();
        _skin.font = _font;
        _normal = new GUIStyle(_skin.label) { fontSize = 18, wordWrap = false };
        _small = new GUIStyle(_normal) { fontSize = 15, wordWrap = true };
        _field = new GUIStyle(_skin.textField) { fontSize = 16, alignment = TextAnchor.MiddleLeft };
        _button = new GUIStyle(_skin.button) { fontSize = 17 };
    }

    [HideFromIl2Cpp]
    private void EnsureInputBlocker()
    {
        if (_blocker is not null) return;
        _blocker = new GameObject("SeraphOfflineHelperInputBlocker");
        UnityEngine.Object.DontDestroyOnLoad(_blocker);
        var canvas = _blocker.AddComponent<Canvas>();
        canvas.renderMode = RenderMode.ScreenSpaceOverlay;
        canvas.sortingOrder = 32760;
        _blocker.AddComponent<UnityEngine.UI.GraphicRaycaster>();
        var shield = new GameObject("PanelRaycastShield");
        shield.transform.SetParent(_blocker.transform, false);
        var image = shield.AddComponent<UnityEngine.UI.Image>();
        image.color = new Color(0, 0, 0, 0.02f);
        image.raycastTarget = true;
        _blockerRect = shield.GetComponent<RectTransform>();
        _blockerRect.anchorMin = new Vector2(0, 1);
        _blockerRect.anchorMax = new Vector2(0, 1);
        _blockerRect.pivot = new Vector2(0, 1);
    }

    [HideFromIl2Cpp]
    private void SyncInputs()
    {
        _externalRevision = HelperRuntime.ExternalSettingsRevision;
        int deckIndex = HelperRuntime.CurrentDeckIndex ?? 0;
        int selectedPosition = FindDeckPosition(_selectedDeckIndex);
        if (HelperRuntime.Decks.Length > 0 && selectedPosition < 0)
        {
            deckIndex = HelperRuntime.Decks[0].Index;
            for (int i = 0; i < HelperRuntime.Decks.Length; i++)
                if (HelperRuntime.Decks[i].Current) { deckIndex = HelperRuntime.Decks[i].Index; break; }
            _selectedDeckIndex = deckIndex;
        }
        else if (selectedPosition >= 0) deckIndex = _selectedDeckIndex;
        _editingMembers = HelperRuntime.ReadDeckMembers(HelperRuntime.FindDeck(deckIndex));
        var rows = HelperRuntime.Settings.SchemaVersion == 1
            ? (deckIndex == (HelperRuntime.CurrentDeckIndex ?? 0) ? HelperRuntime.Settings.Styles.ToArray() : Array.Empty<StyleOverride>())
            : HelperRuntime.Settings.RowsForDeck(deckIndex);
        _membershipSignature = MembershipSignature(_editingMembers);
        for (int r = 0; r < 6; r++)
        {
            var member = _editingMembers.FirstOrDefault(x => x.Position == r);
            var row = member is null ? null : rows.FirstOrDefault(x => x.StyleId == member.StyleId);
            _rowEnabled[r] = row?.Enabled ?? false;
            for (int c = 0; c < 8; c++) _inputs[r][c] = row is null ? "" : row.Values[c].ToString(CultureInfo.InvariantCulture);
        }
        _arcadePower = HelperRuntime.Settings.ArcadePower.ToString(CultureInfo.InvariantCulture);
        _arcadeEndurance = HelperRuntime.Settings.ArcadeEndurance.ToString(CultureInfo.InvariantCulture);
    }

    [HideFromIl2Cpp]
    private static int FindDeckPosition(int index)
    {
        for (int i = 0; i < HelperRuntime.Decks.Length; i++)
            if (HelperRuntime.Decks[i].Index == index) return i;
        return -1;
    }

    [HideFromIl2Cpp]
    private static string MembershipSignature(Member[] members) =>
        string.Join(";", members.Where(x => x.StyleId != 0).Select(x => x.StyleId).OrderBy(x => x));

    [HideFromIl2Cpp]
    private void ApplyAttributes()
    {
        if (!Hooks.Stats.Available) { HelperRuntime.Message = Hooks.Stats.Status; return; }
        int deckIndex = _selectedDeckIndex;
        var deck = HelperRuntime.FindDeck(deckIndex);
        if (deck is null) { HelperRuntime.Message = "所选队伍没有可应用的编组"; return; }
        var members = HelperRuntime.ReadDeckMembers(deck);
        string signature = MembershipSignature(members);
        if (signature != _membershipSignature)
        {
            HelperRuntime.Message = "所选队伍的风格成员已变化，本次未应用；请重新读取该队原值";
            return;
        }
        var styleIds = members.Where(x => x.StyleId != 0).Select(x => x.StyleId).ToArray();
        if (styleIds.Distinct().Count() != styleIds.Length)
        {
            HelperRuntime.Message = "同一队伍存在重复风格，无法确定绑定；本次未应用任何属性";
            return;
        }
        var existing = HelperRuntime.Settings.SchemaVersion == 1 && deckIndex == (HelperRuntime.CurrentDeckIndex ?? 0)
            ? HelperRuntime.Settings.Styles.ToArray()
            : HelperRuntime.Settings.SchemaVersion == HelperSettings.CurrentSchema
                ? HelperRuntime.Settings.RowsForDeck(deckIndex)
                : Array.Empty<StyleOverride>();
        if (members.Any(member => member.StyleId != 0 && !existing.Any(row => row.StyleId == member.StyleId)))
        {
            HelperRuntime.Message = "存在尚未读取原值的风格，本次未应用；请重新读取该队原值";
            return;
        }
        var rows = new StyleOverride[6];
        for (int r = 0; r < 6; r++)
        {
            var member = members.FirstOrDefault(x => x.Position == r);
            rows[r] = new StyleOverride { DeckIndex = deckIndex, Position = r, StyleId = member?.StyleId ?? 0, Enabled = _rowEnabled[r] && member?.StyleId > 0 };
            if (member is null) continue;
            for (int c = 0; c < 8; c++)
            {
                if (!Numbers.TryEditorValue(_inputs[r][c], c, out var value))
                {
                    HelperRuntime.Message = $"第 {r + 1} 人的 {ColumnNames[c]} 无效；本次没有应用任何属性";
                    return;
                }
                rows[r].Values[c] = value;
            }
        }
        var previous = HelperRuntime.Settings.Styles;
        var previousSchema = HelperRuntime.Settings.SchemaVersion;
        try
        {
            if (HelperRuntime.Settings.SchemaVersion == 1) HelperRuntime.Settings.Migrate(deckIndex);
            HelperRuntime.Settings.ReplaceDeck(deckIndex, rows);
        }
        catch
        {
            HelperRuntime.Settings.Styles = previous;
            HelperRuntime.Settings.SchemaVersion = previousSchema;
            throw;
        }
        HelperRuntime.Settings.StatsEnabled = HelperRuntime.Settings.Styles.Any(x => x.Enabled);
        HelperRuntime.Changed();
        HelperRuntime.Message = $"已应用队伍 {deckIndex} 的 {rows.Count(x => x.Enabled)} 个风格；其他队伍未改动";
    }

    [HideFromIl2Cpp]
    private void ApplyArcade()
    {
        if (!Numbers.TryEditorValue(_arcadePower, 2, out var power) || !Numbers.TryEditorValue(_arcadeEndurance, 2, out var endurance))
        {
            HelperRuntime.Message = "力气、耐久应为 0 到 1000000 的整数";
            return;
        }
        HelperRuntime.Settings.ArcadePower = power;
        HelperRuntime.Settings.ArcadeEndurance = endurance;
        HelperRuntime.Settings.ArcadeOverride = true;
        HelperRuntime.Settings.ArcadeUncapped = true;
        HelperRuntime.Changed();
        HelperRuntime.Message = $"已指定战局力气 {power}、耐久 {endurance}";
    }

    [HideFromIl2Cpp]
    private bool FeatureToggle(float x, float y, float width, bool value, string text, FeatureState feature)
    {
        bool old = GUI.enabled;
        GUI.enabled = value || RuntimeGate.Allowed && feature.Available;
        bool result = GUI.Toggle(new Rect(x, y, width, 29), value, Content(text), _skin!.toggle);
        GUI.enabled = old;
        return result;
    }

    [HideFromIl2Cpp]
    private void ModeButton(float x, float y, float width, string label, SpMode mode)
    {
        bool old = GUI.enabled;
        GUI.enabled = mode == SpMode.Off || RuntimeGate.Allowed && Hooks.Sp.Available;
        var color = GUI.backgroundColor;
        if (HelperRuntime.Settings.SpMode == mode) GUI.backgroundColor = new Color(0.45f, 0.85f, 0.58f);
        bool pressed = Button(x, y, width, label);
        GUI.backgroundColor = color;
        GUI.enabled = old;
        if (pressed && HelperRuntime.Settings.SpMode != mode)
        {
            HelperRuntime.Settings.SpMode = mode;
            HelperRuntime.Changed();
            HelperRuntime.Message = mode == SpMode.Opening99 ? "开局 SP 99 已启用，当前已加载的玩家也会补到 99" :
                mode == SpMode.FreeSkills ? "技能 SP 零消耗已启用" : "SP 辅助已关闭";
        }
    }

    [HideFromIl2Cpp]
    private void Label(float x, float y, float width, string text, float height = 28, bool small = false) =>
        GUI.Label(new Rect(x, y, width, height), text, small ? _small! : _normal!);

    [HideFromIl2Cpp]
    private bool Button(float x, float y, float width, string text) =>
        GUI.Button(new Rect(x, y, width, 32), Content(text), _button!);

    [HideFromIl2Cpp]
    private GUIContent Content(string text)
    {
        if (!_contents.TryGetValue(text, out var value)) { value = new GUIContent(text); _contents[text] = value; }
        return value;
    }

    [HideFromIl2Cpp]
    private string TextField(int hint, Rect rectangle, string text, int maxLength)
    {
        if (!_fieldContents.TryGetValue(hint, out var content)) { content = new GUIContent(text); _fieldContents[hint] = content; }
        content.text = text;
        int control = GUIUtility.GetControlID(880613 + hint, FocusType.Keyboard, rectangle);
        // Unity stripped the convenience TextField wrapper in this build. Its
        // actual editor implementation and keyboard-control API are present.
        GUI.DoTextField(rectangle, control, content, false, maxLength, _field!);
        return content.text;
    }

    [HideFromIl2Cpp]
    private void Close() { _visible = false; _blocker?.SetActive(false); }
}
