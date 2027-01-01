using BepInEx;
using BepInEx.Logging;
using Lily;
using Lily.Battle;
using Seraph.OfflineHelper.Core;

namespace Seraph.OfflineHelper;

internal sealed record Member(IDomainCharacterSlot Slot, int DeckIndex, long StyleId, string Name, int Position);
internal sealed record DeckInfo(int Index, string Name, bool Current);

internal static class HelperRuntime
{
    internal static ManualLogSource Log = null!;
    internal static HelperSettings Settings = new();
    internal static SettingsStore Store = null!;
    internal static string Message = "F8 打开或关闭面板";
    internal static Member[] Members = Array.Empty<Member>();
    internal static DeckInfo[] Decks = Array.Empty<DeckInfo>();
    internal static Dictionary<long, StyleOverride> Bindings = new();
    internal static bool GameReady { get; private set; }
    internal static long Revision { get; private set; }
    internal static long ExternalSettingsRevision { get; private set; }
    private static string _arcadeSignature = "";
    private static string _memberSignature = "";
    private static string _deckSignature = "";
    private static DateTime _nextSettingsRead;
    private static bool _lastAllowed;
    private static string _lastError = "";
    private static bool _initialized;
    private static PartyStateContext? _partyContext;
    private static bool _partyActive;

    internal static void Invalidate() => Revision++;

    internal static void Initialize(ManualLogSource log)
    {
        Log = log;
        Store = new SettingsStore(Path.Combine(Paths.ConfigPath, "seraph.offlinehelper.json"));
        Settings = Store.Load(out var error);
        if (error is not null) Message = "配置读取失败，已关闭所有功能；原配置保留：" + error;
        RuntimeGate.Initialize();
        Hooks.Install();
        _initialized = true;
    }

    internal static void Tick()
    {
        if (!_initialized) return;
        if (DateTime.UtcNow >= _nextSettingsRead)
        {
            _nextSettingsRead = DateTime.UtcNow.AddSeconds(1);
            if (Store.TryReload(out var settings, out var error))
            {
                Settings = settings;
                Revision++;
                ExternalSettingsRevision++;
                Message = error is null ? "已重新读取辅助配置" : "配置读取失败，已关闭全部功能；原配置保留：" + error;
                if (error is not null) Log.LogWarning(Message);
            }
        }
        RuntimeGate.Tick();
        try
        {
            GameReady = Domain.Instance is not null && Domain.Instance.isUserDataLoaded;
            if (!GameReady)
            {
                BattleTracker.Clear();
                if (Members.Length > 0 || Bindings.Count > 0) Revision++;
                Members = Array.Empty<Member>();
                Decks = Array.Empty<DeckInfo>();
                Bindings = new();
                _memberSignature = "";
                _deckSignature = "";
                _partyContext = null;
                _partyActive = false;
                return;
            }
            bool allowed = RuntimeGate.Allowed;
            if (_lastAllowed != allowed)
            {
                _lastAllowed = allowed;
                Revision++;
                Log.LogInfo(allowed ? "已核实实际 API 指向本地服务" : "离线环境失效：已停止修改并恢复战斗基础属性");
            }
            RefreshArcadeCache();
            RefreshDecks();
            BattleTracker.SyncContext();
            RefreshMembers();
            BattleTracker.ApplyAll();
            if (Hooks.DungeonActive())
            {
                var data = Lily.Master.UserData.Instance?.currentExpedition;
                var current = Domain.expedition.current;
                if (data is not null && data.id == current.id && data.state == fbschema.ExpeditionState.Playing && data.cost != 100)
                {
                    data.setCost(100);
                    Hooks.Dungeon.Hit();
                }
            }
        }
        catch (Exception e)
        {
            string key = e.GetType().Name + ": " + e.Message;
            if (key != _lastError) { _lastError = key; Log.LogWarning("辅助状态检查：" + key); }
        }
    }

    private static void RefreshArcadeCache()
    {
        var party = Domain.arcade?.partyStatus;
        bool effective = Hooks.ArcadeActive(party);
        string signature = $"{party?.Pointer}:{effective}:{Settings.ArcadeOverride}:{Settings.ArcadePower}:{Settings.ArcadeEndurance}";
        if (signature == _arcadeSignature) return;
        _arcadeSignature = signature;
        party?.ResetCache();
        Revision++;
    }

    internal static void ObservePartyContext(PartyStateContext context)
    {
        _partyContext = context;
        _partyActive = true;
        RefreshDecks();
    }

    internal static void BeginParty() => _partyActive = true;
    internal static void EndParty()
    {
        _partyActive = false;
        _partyContext = null;
        RefreshDecks();
    }

    internal static DomainDeck? CurrentDeck
    {
        get
        {
            if (!GameReady) return null;
            return _partyActive ? _partyContext?.currentDeck ?? Domain.deck?.currentOrFixedOrCustomDeck : Domain.deck?.currentOrFixedOrCustomDeck;
        }
    }
    internal static int? CurrentDeckIndex => CurrentDeck?.deckIndex;

    internal static DomainDeck? FindDeck(int index)
    {
        if (!GameReady) return null;
        if (_partyActive && _partyContext?.displayableDecks is not null)
        {
            var displayedDecks = _partyContext.displayableDecks;
            for (int i = 0; i < displayedDecks.Count; i++)
            {
                var deck = displayedDecks[i];
                if (deck is not null && deck.deckIndex == index) return deck;
            }
        }
        return Domain.deck?.GetDeck(index);
    }

    internal static Member[] ReadDeckMembers(DomainDeck? deck)
    {
        if (deck?.slots is not null)
        {
            var list = new List<Member>();
            for (int i = 0; i < deck.slots.Count; i++)
            {
                var position = deck.slots[i];
                if (position is null || position.slotIndex is < 0 or > 5) continue;
                var slot = position.characterSlot;
                var card = slot?.card;
                if (slot is null || card is null) continue;
                list.Add(new Member(slot, slot.deckIndex, card.id, card.extendedName, position.slotIndex));
            }
            return list.OrderBy(x => x.Position).Take(6).ToArray();
        }
        return Array.Empty<Member>();
    }

    private static void RefreshDecks()
    {
        if (!GameReady) { Decks = Array.Empty<DeckInfo>(); _deckSignature = ""; return; }
        var list = new List<DomainDeck>();
        if (_partyActive && _partyContext?.displayableDecks is not null)
        {
            for (int i = 0; i < _partyContext.displayableDecks.Count; i++)
            {
                var deck = _partyContext.displayableDecks[i];
                if (deck is not null) list.Add(deck);
            }
        }
        if (list.Count == 0)
        {
            var current = CurrentDeck;
            if (current is not null) list.Add(current);
        }
        var currentIndex = CurrentDeck?.deckIndex;
        var distinct = list.Where(deck => deck is not null).GroupBy(deck => deck.deckIndex).Select(group => group.First()).Take(HelperSettings.MaximumDecks).ToArray();
        Decks = distinct.Select(deck => new DeckInfo(deck.deckIndex, DeckLabel(deck), deck.deckIndex == currentIndex)).ToArray();
        string signature = string.Join(";", Decks.Select(deck => $"{deck.Index}:{deck.Current}")) + "|" + (_partyContext?.GetHashCode() ?? 0);
        if (signature != _deckSignature) { _deckSignature = signature; Revision++; }
    }

    private static string DeckLabel(DomainDeck deck)
    {
        int index = deck.deckIndex;
        if (index == -10) return "异时层中央";
        if (index is >= -18 and <= -11) return $"异时层卫星 {-index - 10}";
        if (index is >= -34 and <= -30) return $"交替队伍 {-index - 29}";
        if (index is >= -38 and <= -35) return $"连续战斗队伍 {-index - 34}";
        if (index == -19) return "变量挑战";
        if (index >= 0) return $"编组 {index + 1}";
        return $"队伍 {index}";
    }

    internal static void RefreshMembers()
    {
        if (!GameReady) return;
        var battle = BattleTracker.GetMembers();
        Members = battle.Length > 0 ? battle : ReadDeckMembers(CurrentDeck);
        Bindings = BindingResolver.Resolve(Settings.Styles, Members.Select(x => new SlotIdentity(x.Slot.Pointer.ToInt64(), x.DeckIndex, x.StyleId)).ToArray());
        string signature = string.Join(";", Members.Select(x => $"{x.DeckIndex}:{x.Position}:{x.Slot.Pointer}:{x.StyleId}")) + "|" +
            string.Join(";", Bindings.OrderBy(x => x.Key).Select(x => $"{x.Key}:{x.Value.DeckIndex}:{x.Value.StyleId}"));
        if (signature != _memberSignature)
        {
            _memberSignature = signature;
            Revision++;
        }
    }

    internal static int[] ReadValues(IDomainCharacterSlot slot, bool original)
    {
        if (original) Hooks.ReadOriginalDepth++;
        DomainArcadePartyStatus? party = null;
        try
        {
            if (original && slot.TryCast<DomainArcadeCharacterSlot>() is not null)
            {
                party = Domain.arcade?.partyStatus;
                party?.ResetCache();
            }
            return new[] { slot.dp, slot.hp, slot.power, slot.dexterity, slot.toughness, slot.spirit, slot.wisdom, slot.luck };
        }
        finally
        {
            if (original)
            {
                try { party?.ResetCache(); }
                finally { Hooks.ReadOriginalDepth--; }
            }
        }
    }

    internal static bool CaptureTeam(int? deckIndex = null)
    {
        if (!GameReady || !RuntimeGate.Allowed)
        {
            Message = "请先进入本地离线存档的编组画面";
            return false;
        }
        int index = deckIndex ?? CurrentDeckIndex ?? -1;
        var deck = FindDeck(index);
        if (deck is null) { Message = "所选队伍没有可读取的编组"; return false; }
        var members = ReadDeckMembers(deck);
        var rows = CaptureRows(index, members);
        var previous = Settings.Styles;
        var previousSchema = Settings.SchemaVersion;
        try
        {
            if (Settings.SchemaVersion == 1) Settings.Migrate(index);
            Settings.ReplaceDeck(index, rows);
        }
        catch
        {
            Settings.Styles = previous;
            Settings.SchemaVersion = previousSchema;
            throw;
        }
        Settings.StatsEnabled = false;
        Changed();
        Message = $"已读取队伍 {DeckLabel(deck!)} 的 {members.Length} 个风格原值；编辑并勾选后点击“应用属性”";
        return true;
    }

    internal static bool CaptureAllTeams()
    {
        if (!GameReady || !RuntimeGate.Allowed)
        {
            Message = "请先进入本地离线存档的编组画面";
            return false;
        }
        RefreshDecks();
        if (Decks.Length == 0) { Message = "当前没有可读取的队伍"; return false; }
        var captured = new List<StyleOverride>();
        var capturedDecks = new int[Decks.Length];
        int count = 0;
        for (int i = 0; i < Decks.Length; i++)
        {
            var info = Decks[i];
            capturedDecks[i] = info.Index;
            var members = ReadDeckMembers(FindDeck(info.Index));
            captured.AddRange(CaptureRows(info.Index, members));
            count += members.Length;
        }
        var previous = Settings.Styles;
        var previousSchema = Settings.SchemaVersion;
        try
        {
            if (Settings.SchemaVersion == 1) Settings.Migrate(capturedDecks[0]);
            Settings.ReplaceDecks(capturedDecks, captured.ToArray());
        }
        catch
        {
            Settings.Styles = previous;
            Settings.SchemaVersion = previousSchema;
            throw;
        }
        Settings.StatsEnabled = false;
        Changed();
        Message = $"已读取 {Decks.Length} 支队伍、{count} 个风格的原值；各队默认关闭，需分别勾选并应用";
        return true;
    }

    private static StyleOverride[] CaptureRows(int deckIndex, Member[] members)
    {
        var rows = Enumerable.Range(0, 6).Select(position => new StyleOverride { DeckIndex = deckIndex, Position = position }).ToArray();
        foreach (var member in members)
            rows[member.Position] = new StyleOverride { DeckIndex = deckIndex, Position = member.Position, StyleId = member.StyleId, Values = ReadValues(member.Slot, true) };
        return rows;
    }

    internal static void Changed(bool save = true)
    {
        if (Settings.SchemaVersion == 1 && CurrentDeckIndex is int deckIndex) Settings.Migrate(deckIndex);
        Settings.Validate();
        Revision++;
        Tick();
        if (!save) return;
        try { Store.Save(Settings); }
        catch (Exception e)
        {
            Message = "当前设置已应用，但保存配置失败：" + e.Message;
            Log.LogWarning(Message);
        }
    }

    internal static void Shutdown()
    {
        if (!_initialized) return;
        Settings.DisableAll();
        Settings.Enabled = false;
        BattleTracker.Clear();
        Decks = Array.Empty<DeckInfo>();
        _partyContext = null;
        _partyActive = false;
        if (GameReady) { try { Domain.arcade?.partyStatus?.ResetCache(); } catch { } }
        Hooks.Uninstall();
        Diagnostics.Tick(stopped: true);
        _initialized = false;
    }

    internal static string ArcadeReadout()
    {
        if (!GameReady) return "等待进入存档";
        try
        {
            var arcade = Domain.arcade;
            if (arcade?.status is null || arcade.status.state is not (fbschema.ArcadeState.Playing or fbschema.ArcadeState.Paused))
                return "当前不在技术模拟战";
            return $"当前力气 {arcade.partyStatus.attackParameter} · 耐久 {arcade.partyStatus.defenseParameter}";
        }
        catch { return "等待战局数据"; }
    }

    internal static string DungeonReadout()
    {
        if (!GameReady) return "等待进入存档";
        try
        {
            var current = Domain.expedition?.current;
            return current is not null && current.state == fbschema.ExpeditionState.Playing ? $"当前体力 {current.cost}" : "当前不在迷宫";
        }
        catch { return "等待迷宫数据"; }
    }
}

internal sealed class BattleSnapshot
{
    internal BattlePlayerData Player { get; }
    internal IntPtr Manager { get; }
    internal long StyleId { get; }
    internal int InitialPosition { get; }
    internal int[] Natural { get; }
    internal int NaturalInitialSp { get; }
    internal long AppliedRevision = -1;
    internal bool OpeningApplied;
    internal bool ArcadeApplied;

    internal BattleSnapshot(IntPtr manager, BattlePlayerData player)
    {
        Player = player;
        Manager = manager;
        StyleId = player.domainCard.id;
        InitialPosition = player.initialPosition;
        Natural = new[] { (int)player._defaultMaxDp_k__BackingField, (int)player._defaultMaxHp_k__BackingField,
            player._power_k__BackingField, player._dexterity_k__BackingField, player._toughness_k__BackingField,
            player._spirit_k__BackingField, player._wisdom_k__BackingField, player._luck_k__BackingField };
        NaturalInitialSp = player._initialSp_k__BackingField;
    }

    internal void Apply(bool forceRestore = false, bool currentTeam = true)
    {
        bool allowed = !forceRestore && currentTeam && Hooks.ReadOriginalDepth == 0 && HelperRuntime.GameReady && RuntimeGate.Allowed && Hooks.Core.Available;
        bool opening = allowed && Hooks.Sp.Available && HelperRuntime.Settings.SpMode == SpMode.Opening99;
        if (opening && !OpeningApplied)
        {
            Player._initialSp_k__BackingField = 99;
            Player.sp = 99;
            Player.expectedSp = 99;
            OpeningApplied = true;
            Hooks.Sp.Hit();
        }
        else if (!opening && OpeningApplied)
        {
            Player._initialSp_k__BackingField = NaturalInitialSp;
            int limit;
            Hooks.ReadOriginalDepth++;
            try { limit = Player.maxSp; }
            finally { Hooks.ReadOriginalDepth--; }
            Player.sp = Math.Min(Player.sp, limit);
            Player.expectedSp = Player.sp;
            OpeningApplied = false;
        }
        if (!forceRestore && AppliedRevision == HelperRuntime.Revision) return;
        var wanted = (int[])Natural.Clone();
        ArcadeApplied = false;
        if (allowed && Hooks.ArcadeActive() && BattleTracker.IsArcadeBattle)
        {
            try
            {
                var slot = Player.domainSlot.TryCast<DomainArcadeCharacterSlot>() ?? BattleTracker.FindArcadeSlot(StyleId);
                if (slot is null) throw new InvalidOperationException("模拟战风格无法匹配当前战斗角色");
                var values = HelperRuntime.ReadValues(slot.Cast<IDomainCharacterSlot>(), false);
                Array.Copy(values, 2, wanted, 2, 6);
                ArcadeApplied = true;
            }
            catch (Exception e) { Hooks.Arcade.Fail(e); }
        }
        if (allowed && currentTeam && Hooks.Stats.Available && HelperRuntime.Settings.StatsEnabled &&
            HelperRuntime.Bindings.TryGetValue(Player.domainSlot.Pointer.ToInt64(), out var row) && row.StyleId == StyleId)
        {
            wanted = row.Values;
            ArcadeApplied = false;
        }
        WriteBase(wanted);
        AppliedRevision = HelperRuntime.Revision;
    }

    internal int[] ReadBase() => new[] { (int)Player._defaultMaxDp_k__BackingField, (int)Player._defaultMaxHp_k__BackingField,
        Player._power_k__BackingField, Player._dexterity_k__BackingField, Player._toughness_k__BackingField,
        Player._spirit_k__BackingField, Player._wisdom_k__BackingField, Player._luck_k__BackingField };

    private void WriteBase(int[] values)
    {
        bool gaugeChange = Player._defaultMaxDp_k__BackingField != values[0] || Player._defaultMaxHp_k__BackingField != values[1];
        bool attributesChange = Player._power_k__BackingField != values[2] || Player._dexterity_k__BackingField != values[3] ||
            Player._toughness_k__BackingField != values[4] || Player._spirit_k__BackingField != values[5] ||
            Player._wisdom_k__BackingField != values[6] || Player._luck_k__BackingField != values[7];
        if (!gaugeChange && !attributesChange) return;
        long oldHpMax = Player.maxHp, oldDpMax = Player.maxDp, hp = Player.hp, dp = Player.dp;
        Player._defaultMaxDp_k__BackingField = values[0];
        Player._defaultMaxHp_k__BackingField = values[1];
        Player._power_k__BackingField = values[2];
        Player._dexterity_k__BackingField = values[3];
        Player._toughness_k__BackingField = values[4];
        Player._spirit_k__BackingField = values[5];
        Player._wisdom_k__BackingField = values[6];
        Player._luck_k__BackingField = values[7];
        if (gaugeChange)
        {
            Player.hp = Numbers.ScaleGauge(hp, oldHpMax, Player.maxHp);
            Player.dp = Numbers.ScaleGauge(dp, oldDpMax, Player.maxDp);
            Player.expectedHp = Player.hp;
            Player.expectedDp = Player.dp;
        }
        Hooks.Stats.Hit();
    }
}

internal static class BattleTracker
{
    private static readonly Dictionary<long, BattleSnapshot> Players = new();
    private static BattleCharacterDataManager? _manager;
    private static BattleModule? _module;
    private static IntPtr _endedModule;
    private static bool _headless;
    private static BattleState? _state;
    private static IntPtr _endedState;
    private static bool _active;
    private static bool _arcade;
    private static HashSet<long> _currentPlayers = new();
    internal static IEnumerable<BattleSnapshot> Snapshots => Players.Values;
    internal static bool IsCurrent(BattleSnapshot snapshot) => _active && _currentPlayers.Contains(snapshot.Player.Pointer.ToInt64());
    internal static bool IsArcadeBattle => _active && _arcade;
    internal static object Context => new { Active = _active, StateObserved = StateMatchesModule(), IsArcade = IsArcadeBattle,
        Headless = _headless, BattleLabel = _module?.parameter?.masterBattleLabel ?? "", ManagerObserved = _manager is not null };

    private static bool StateMatchesModule() => _state is not null && _module is not null && _state.battleModule?.Pointer == _module.Pointer;

    internal static void PrepareModule(BattleModule module, bool? headless = null)
    {
        if (_module?.Pointer != module.Pointer)
        {
            ClearPlayers();
            _module = module;
            _headless = headless ?? false;
            _endedModule = IntPtr.Zero;
            SetContext(false, false);
        }
        else if (headless is not null) _headless = headless.Value;
    }

    internal static void ObserveContext()
    {
        if (!HelperRuntime.GameReady || Diagnostics.IsReading || Hooks.ReadOriginalDepth > 0) return;
        try
        {
            var state = BattleState.Instance;
            if (state is not null && state.Pointer != _endedState) _state = state;
            var module = BattleModule.Instance;
            if (module is not null && module.Pointer != _endedModule && (!_headless || module.Pointer == _module?.Pointer))
                PrepareModule(module);
        }
        catch { }
    }

    internal static void BeginState(BattleState state)
    {
        _endedState = IntPtr.Zero;
        _state = state;
        if (state.battleModule is not null) PrepareModule(state.battleModule, false);
        HelperRuntime.Invalidate();
    }

    internal static void EndState(BattleState state)
    {
        if (_state?.Pointer != state.Pointer) return;
        _endedState = state.Pointer;
        if (_module is not null && state.battleModule?.Pointer == _module.Pointer) EndModule(_module);
        _state = null;
    }

    internal static void EndModule(BattleModule module)
    {
        if (_module?.Pointer != module.Pointer) return;
        Diagnostics.RecordArcadeBattle("ended");
        _endedModule = module.Pointer;
        ClearPlayers();
        _module = null;
        _headless = false;
        SetContext(false, false);
    }

    private static void SetContext(bool active, bool arcade)
    {
        if (_active != active || _arcade != arcade) HelperRuntime.Invalidate();
        _active = active;
        _arcade = arcade;
    }

    internal static void SyncContext()
    {
        ObserveContext();
        if (_module is null && _state?.battleModule is not null && _state.Pointer != _endedState) PrepareModule(_state.battleModule, false);
        var module = _module;
        var manager = module?.characterDataManager;
        if (manager is null) { SetContext(false, false); return; }
        bool stateMatches = StateMatchesModule();
        bool active = stateMatches && _state!.isLoading || !module!.IsEnd;
        bool arcade = stateMatches && _state!.isArcadeBattle;
        if (!arcade)
        {
            var list = manager.playerList;
            if (list is not null)
                for (int i = 0; i < list.Count; i++)
                    if (list[i]?.TryCast<BattlePlayerData>()?.domainSlot?.TryCast<DomainArcadeCharacterSlot>() is not null) { arcade = true; break; }
        }
        SetContext(active, active && arcade);
        if (!active) return;
        RegisterManager(manager);
    }

    internal static DomainArcadeCharacterSlot? FindArcadeSlot(long styleId)
    {
        var slots = Domain.arcade?.battleStatus?.characterSlotList;
        if (slots is null) return null;
        DomainArcadeCharacterSlot? result = null;
        for (int i = 0; i < slots.Count; i++)
        {
            var slot = slots[i];
            if (slot?.card?.id != styleId) continue;
            if (result is not null) return null;
            result = slot;
        }
        return result;
    }

    internal static void RegisterManager(BattleCharacterDataManager manager)
    {
        if (_manager?.Pointer != manager.Pointer)
        {
            ClearPlayers();
            _manager = manager;
            HelperRuntime.Invalidate();
        }
        var list = manager.playerList;
        if (list is null) return;
        for (int i = 0; i < list.Count; i++)
        {
            var player = list[i]?.TryCast<BattlePlayerData>();
            if (player is not null && player.isPlayer) Register(manager, player);
        }
    }

    internal static void Register(BattleCharacterDataManager manager, BattlePlayerData player)
    {
        if (_manager?.Pointer != manager.Pointer)
        {
            ClearPlayers();
            _manager = manager;
        }
        if (!player.isPlayer || player.initialPosition is < 0 or > 5 || player.domainSlot is null || player.domainCard is null) return;
        if (Players.ContainsKey(player.Pointer.ToInt64())) return;
        var snapshot = new BattleSnapshot(manager.Pointer, player);
        Players[player.Pointer.ToInt64()] = snapshot;
        Hooks.Core.Hit();
        HelperRuntime.RefreshMembers();
        snapshot.Apply(currentTeam: IsCurrent(snapshot));
    }

    internal static Member[] GetMembers()
    {
        if (!_active) { _currentPlayers.Clear(); return Array.Empty<Member>(); }
        var active = new HashSet<long>();
        var current = _manager?.playerList;
        if (current is not null)
        {
            for (int i = 0; i < current.Count; i++)
            {
                var player = current[i];
                if (player is not null && player.isPlayer) active.Add(player.Pointer.ToInt64());
            }
        }
        if (!_currentPlayers.SetEquals(active)) HelperRuntime.Invalidate();
        _currentPlayers = active;
        var selected = FormationResolver.Select(Players.Select(x => new PositionedSlot(new SlotIdentity(x.Key, x.Value.Player.domainSlot.deckIndex, x.Value.StyleId), x.Value.InitialPosition)), active);
        return selected.Select(x => Players[x.Identity.Pointer])
            .Select(x => new Member(x.Player.domainSlot, x.Player.domainSlot.deckIndex, x.StyleId, x.Player.domainCard.extendedName, x.InitialPosition)).ToArray();
    }

    internal static void ApplyAll()
    {
        foreach (var snapshot in Players.Values)
        {
            try { snapshot.Apply(currentTeam: IsCurrent(snapshot)); }
            catch (Exception e) { if (snapshot.ArcadeApplied) Hooks.Arcade.Fail(e); else Hooks.Stats.Fail(e); }
        }
    }

    internal static void RestoreAll()
    {
        foreach (var snapshot in Players.Values)
        {
            try { snapshot.Apply(forceRestore: true); }
            catch (Exception e) { HelperRuntime.Log.LogWarning("恢复战斗基础属性失败：" + e.Message); }
        }
    }

    internal static void DisposeManager(IntPtr manager)
    {
        if (_manager?.Pointer != manager) return;
        if (_module is not null) EndModule(_module);
        else ClearPlayers();
    }

    internal static void Clear()
    {
        ClearPlayers();
        _state = null;
        _module = null;
        _endedModule = IntPtr.Zero;
        _headless = false;
        _endedState = IntPtr.Zero;
        SetContext(false, false);
    }

    private static void ClearPlayers()
    {
        RestoreAll();
        Players.Clear();
        _currentPlayers.Clear();
        _manager = null;
    }

    internal static string Readout()
    {
        if (Players.Count == 0) return "战斗单位待载入";
        return "玩家 SP：" + string.Join(" / ", Players.Values.Where(IsCurrent).OrderBy(x => x.InitialPosition).Select(x => x.Player.sp.ToString()));
    }
}
