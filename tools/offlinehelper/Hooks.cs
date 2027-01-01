using System.Reflection;
using System.Runtime.CompilerServices;
using System.Runtime.InteropServices;
using HarmonyLib;
using Il2CppInterop.Common;
using Il2CppInterop.Runtime.InteropTypes;
using Lily;
using Lily.Battle;
using FlatbufferNative;
using Seraph.OfflineHelper.Core;

namespace Seraph.OfflineHelper;

internal sealed class FeatureState
{
    internal string Name { get; }
    internal bool Installed { get; set; }
    internal bool Faulted { get; private set; }
    internal long Hits;
    internal long DiagnosticHits;
    internal string Detail { get; set; } = "尚未检查";
    internal FeatureState(string name) => Name = name;
    internal bool Available => Installed && !Faulted;
    internal void Hit()
    {
        if (Diagnostics.IsReading) Interlocked.Increment(ref DiagnosticHits);
        else Interlocked.Increment(ref Hits);
    }
    internal void Fail(Exception e)
    {
        if (Faulted) return;
        Faulted = true;
        Detail = e.GetType().Name + ": " + e.Message;
        HelperRuntime.Invalidate();
        HelperRuntime.Log.LogWarning($"{Name} 已自动停用：{Detail}");
    }
    internal string Status => !Available ? "不可用：" + Detail : Hits > 0 ? $"已触发 {Hits} 次" : "接口就绪，待触发";
}

internal static class Hooks
{
    internal static readonly FeatureState Core = new("战斗单位识别");
    internal static readonly FeatureState Party = new("多队伍编组");
    internal static readonly FeatureState Stats = new("六人属性");
    internal static readonly FeatureState Sp = new("SP");
    internal static readonly FeatureState Dungeon = new("迷宫体力");
    internal static readonly FeatureState Arcade = new("技术模拟战");
    private static readonly List<Harmony> Owners = new();

    [ThreadStatic] internal static int ReadOriginalDepth;
    internal static bool CanChange => ReadOriginalDepth == 0 && HelperRuntime.GameReady && RuntimeGate.Allowed;
    internal static bool FreeSp => CanChange && Core.Available && Sp.Available && HelperRuntime.Settings.SpMode == SpMode.FreeSkills;
    internal static bool OpeningSp => CanChange && Core.Available && Sp.Available && HelperRuntime.Settings.SpMode == SpMode.Opening99;

    internal static void Install()
    {
        InstallGroup("core", Core, () =>
        {
            Patch(typeof(BattleCharacterDataManager), "CreateBattlePlayerData", new[] { typeof(IDomainCharacterSlot), typeof(Team), typeof(int) },
                nameof(CreatePrefix), nameof(CreatePostfix), nameof(CreateFinalizer));
            Patch(typeof(BattleModule), "CreateCharacterDataManager", Type.EmptyTypes,
                nameof(ModuleCreatePrefix), nameof(ModuleReadyPostfix), nameof(CreateFinalizer));
            Patch(typeof(BattleModule), "OnStateBegin", Type.EmptyTypes,
                nameof(ModuleBeginPrefix), nameof(ModuleReadyPostfix), nameof(CreateFinalizer));
            Patch(typeof(BattleModule), "InitLogicForHeadless", new[] { typeof(BattleCharacterViewManager) },
                nameof(HeadlessBeginPrefix), nameof(ModuleReadyPostfix), nameof(CreateFinalizer));
            Patch(typeof(BattleModule), "OnStateEnd", Type.EmptyTypes, prefix: nameof(ModuleEndPrefix));
            Patch(typeof(BattleModule), "Dispose", Type.EmptyTypes, prefix: nameof(ModuleEndPrefix));
            Patch(typeof(BattleCharacterDataManager), "Dispose", Type.EmptyTypes, nameof(DisposePrefix));
            Patch(typeof(BattleState), "OnStateBegin", Type.EmptyTypes, prefix: nameof(StateBeginPrefix), postfix: nameof(StateBeginPostfix));
            Patch(typeof(BattleState), "OnStateEnd", Type.EmptyTypes, prefix: nameof(StateEndPrefix));
        });
        InstallGroup("party", Party, () =>
        {
            PatchByName(typeof(PartyTopState), "InitializeUI", postfix: nameof(PartyReadyPostfix));
            PatchByName(typeof(PartyState), "OnStateBegin", postfix: nameof(PartyBeginPostfix));
            PatchByName(typeof(PartyState), "OnStateEnd", prefix: nameof(PartyEndPrefix));
        });
        if (Core.Available)
        {
            InstallGroup("stats", Stats, () =>
            {
                Patch(typeof(DomainCharacterSlot), "CalcSlotParameter", new[] { typeof(AbilityType), typeof(DomainCard), typeof(bool), typeof(bool) }, postfix: nameof(SlotPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "CalcSlotParameter", new[] { typeof(AbilityType), typeof(DomainCard) }, postfix: nameof(SlotPostfix));
                // Arcade's six attribute getters read the party cache directly;
                // they do not call CalcSlotParameter like its HP/DP getters do.
                Patch(typeof(DomainArcadeCharacterSlot), "get_power", Type.EmptyTypes, postfix: nameof(ArcadeSlotPowerPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "get_dexterity", Type.EmptyTypes, postfix: nameof(ArcadeSlotDexterityPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "get_toughness", Type.EmptyTypes, postfix: nameof(ArcadeSlotToughnessPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "get_spirit", Type.EmptyTypes, postfix: nameof(ArcadeSlotSpiritPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "get_wisdom", Type.EmptyTypes, postfix: nameof(ArcadeSlotWisdomPostfix));
                Patch(typeof(DomainArcadeCharacterSlot), "get_luck", Type.EmptyTypes, postfix: nameof(ArcadeSlotLuckPostfix));
            });
            InstallGroup("sp", Sp, () =>
            {
                Patch(typeof(BattleCharacterData), "GetConsumeSp", new[] { typeof(IDomainSkill) }, postfix: nameof(CostPostfix));
                Patch(typeof(BattleCharacterData), "GetConsumeSp", new[] { typeof(IDomainSkill), typeof(Il2CppSystem.Collections.Generic.HashSet<ISpecialStatus>).MakeByRefType() }, postfix: nameof(CostPostfix));
                Patch(typeof(BattleCharacterData), "GetSelectedConsumeSp", new[] { typeof(IBattleSkill) }, postfix: nameof(CostPostfix));
                Patch(typeof(BattleCharacterData), "PreConsumeSp", new[] { typeof(IDomainSkill) }, postfix: nameof(PreConsumePostfix));
                Patch(typeof(BattleCharacterData), "ConsumeSp", Type.EmptyTypes, prefix: nameof(ConsumePrefix), postfix: nameof(ConsumePostfix));
                Patch(typeof(BattlePlayerData), "get_maxSp", Type.EmptyTypes, postfix: nameof(MaxSpPostfix));
                Patch(typeof(BattleCharacterData), "ResetXp", Type.EmptyTypes, postfix: nameof(ResetXpPostfix));
                Patch(typeof(BattleCharacterData), "ResetXpByCharacterStatus", new[] { typeof(DomainCharacterStatusBase) }, postfix: nameof(ResetXpPostfix));
                Patch(typeof(BattleCharacterData), "ResetXpByWildAreaStatus", new[] { typeof(DomainWildArea) }, postfix: nameof(ResetXpPostfix));
                Patch(typeof(BattleCharacterData), "ResetXpByWildAreaStatusV2", new[] { typeof(DomainWildArea), typeof(DomainCharacterStatusBase) }, postfix: nameof(ResetXpPostfix));
                Patch(typeof(BattleCharacterData), "ResetXpByPrevCharacterStatus", new[] { typeof(PrevPlayerStatus) }, postfix: nameof(ResetXpPostfix));
            });
        }
        InstallGroup("dungeon", Dungeon, () =>
        {
            Patch(typeof(DomainExpedition), "ConsumeExpeditionCost", new[] { typeof(int) }, prefix: nameof(DungeonConsumePrefix), postfix: nameof(DungeonConsumePostfix));
            Patch(typeof(fbschema.UserCurrentExpedition), "setCost", new[] { typeof(int) }, prefix: nameof(DungeonSetPrefix));
        });
        InstallGroup("arcade", Arcade, () =>
        {
            Patch(typeof(DomainArcadePartyStatus), "CalculateParameter", new[] { typeof(int), typeof(AbilityType), typeof(bool) }, postfix: nameof(ArcadeParameterPostfix));
            Patch(typeof(DomainArcadePartyStatus), "get_attackParameter", Type.EmptyTypes, postfix: nameof(ArcadeAttackPostfix));
            Patch(typeof(DomainArcadePartyStatus), "get_defenseParameter", Type.EmptyTypes, postfix: nameof(ArcadeDefensePostfix));
        });
    }

    private static Harmony? _installing;
    private static HashSet<IntPtr>? _nativePointers;

    private static void InstallGroup(string id, FeatureState feature, Action install)
    {
        var owner = new Harmony("seraph.offlinehelper." + id);
        _installing = owner;
        _nativePointers = new HashSet<IntPtr>();
        try
        {
            install();
            Owners.Add(owner);
            feature.Installed = true;
            feature.Detail = "接口检查通过";
            HelperRuntime.Log.LogInfo(feature.Name + "：接口已安装（尚不代表游戏内验证）");
        }
        catch (Exception e)
        {
            owner.UnpatchSelf();
            feature.Fail(e);
        }
        finally { _installing = null; _nativePointers = null; }
    }

    private static void Patch(Type type, string name, Type[] parameters, string? prefix = null, string? postfix = null, string? finalizer = null)
    {
        var method = type.GetMethod(name, BindingFlags.Public | BindingFlags.NonPublic | BindingFlags.Instance | BindingFlags.Static, null, parameters, null)
            ?? throw new MissingMethodException(type.FullName, name);
        PatchMethod(type, method, name, prefix, postfix, finalizer);
    }

    private static void PatchByName(Type type, string name, string? prefix = null, string? postfix = null, string? finalizer = null)
    {
        var method = AccessTools.Method(type, name) ?? throw new MissingMethodException(type.FullName, name);
        PatchMethod(type, method, name, prefix, postfix, finalizer);
    }

    private static void PatchMethod(Type type, MethodBase method, string name, string? prefix, string? postfix, string? finalizer)
    {
        RuntimeHelpers.RunClassConstructor(type.TypeHandle);
        var pointerField = Il2CppInteropUtils.GetIl2CppMethodInfoPointerFieldForGeneratedMethod(method)
            ?? throw new InvalidOperationException("不是可挂钩的 IL2CPP 方法：" + type.Name + "." + name);
        var info = (IntPtr)(pointerField.GetValue(null) ?? IntPtr.Zero);
        var native = info != IntPtr.Zero ? Marshal.ReadIntPtr(info) : IntPtr.Zero;
        if (native == IntPtr.Zero || !_nativePointers!.Add(native)) throw new InvalidOperationException("方法为空或共享原生入口：" + type.Name + "." + name);
        HarmonyMethod? Handler(string? handler) => handler is null ? null : new HarmonyMethod(typeof(Hooks).GetMethod(handler, BindingFlags.Static | BindingFlags.NonPublic)!);
        _installing!.Patch(method, Handler(prefix), Handler(postfix), finalizer: Handler(finalizer));
    }

    internal static void Uninstall()
    {
        foreach (var owner in Owners) { try { owner.UnpatchSelf(); } catch { } }
        Owners.Clear();
    }

    private static BattlePlayerData? Player(BattleCharacterData data)
    {
        var player = data.TryCast<BattlePlayerData>();
        return player is not null && player.isPlayer ? player : null;
    }

    private static void PartyReadyPostfix(PartyStateContext _context)
    {
        try { HelperRuntime.ObservePartyContext(_context); Party.Hit(); }
        catch (Exception e) { Party.Fail(e); }
    }

    private static void PartyBeginPostfix()
    {
        try { HelperRuntime.BeginParty(); Party.Hit(); }
        catch (Exception e) { Party.Fail(e); }
    }

    private static void PartyEndPrefix()
    {
        try { HelperRuntime.EndParty(); Party.Hit(); }
        catch (Exception e) { Party.Fail(e); }
    }

    // Read natural constructor inputs so that disabling an override can restore
    // the original runtime base fields, including HP/DP and opening SP.
    private static void CreatePrefix(ref int __state)
    {
        __state = ReadOriginalDepth;
        ReadOriginalDepth++;
        try
        {
            if (HelperRuntime.GameReady && Arcade.Available && HelperRuntime.Settings.ArcadeUncapped)
                Domain.arcade?.partyStatus?.ResetCache();
        }
        catch (Exception e) { Arcade.Fail(e); }
    }

    private static void CreatePostfix(BattleCharacterDataManager __instance, BattleCharacterData __result, int __state)
    {
        ReadOriginalDepth = __state;
        try
        {
            if (__result is null) return;
            var player = Player(__result);
            if (player is null) return;
            BattleTracker.ObserveContext();
            if (HelperRuntime.GameReady && Arcade.Available && HelperRuntime.Settings.ArcadeUncapped)
                Domain.arcade?.partyStatus?.ResetCache();
            BattleTracker.Register(__instance, player);
        }
        catch (Exception e) { Core.Fail(e); }
    }

    private static Exception? CreateFinalizer(Exception? __exception, int __state)
    {
        ReadOriginalDepth = __state;
        return __exception;
    }

    private static void ModuleCreatePrefix(BattleModule __instance, ref int __state)
    {
        CreatePrefix(ref __state);
        BattleTracker.PrepareModule(__instance);
    }

    private static void ModuleBeginPrefix(BattleModule __instance, ref int __state)
    {
        CreatePrefix(ref __state);
        BattleTracker.PrepareModule(__instance, false);
    }

    private static void HeadlessBeginPrefix(BattleModule __instance, ref int __state)
    {
        CreatePrefix(ref __state);
        BattleTracker.PrepareModule(__instance, true);
    }

    private static void ModuleReadyPostfix(BattleModule __instance, int __state)
    {
        ReadOriginalDepth = __state;
        try
        {
            if (!HelperRuntime.GameReady) return;
            BattleTracker.PrepareModule(__instance);
            Domain.arcade?.partyStatus?.ResetCache();
            BattleTracker.SyncContext();
            HelperRuntime.RefreshMembers();
            BattleTracker.ApplyAll();
            if (ReadOriginalDepth == 0) Diagnostics.RecordArcadeBattle("initialized");
        }
        catch (Exception e) { Core.Fail(e); }
    }

    private static void ModuleEndPrefix(BattleModule __instance) => BattleTracker.EndModule(__instance);

    private static void StateBeginPrefix(BattleState __instance) => BattleTracker.BeginState(__instance);
    private static void StateBeginPostfix(BattleState __instance) => BattleTracker.BeginState(__instance);
    private static void StateEndPrefix(BattleState __instance) => BattleTracker.EndState(__instance);

    private static void DisposePrefix(BattleCharacterDataManager __instance)
    {
        try { BattleTracker.DisposeManager(__instance.Pointer); }
        catch (Exception e) { Core.Fail(e); }
    }

    private static void SlotPostfix(Il2CppObjectBase __instance, AbilityType __0, DomainCard? __1, ref int __result)
    {
        try
        {
            if (!CanChange || !Stats.Available || !HelperRuntime.Settings.StatsEnabled) return;
            if (!HelperRuntime.Bindings.TryGetValue(__instance.Pointer.ToInt64(), out var row)) return;
            if (__1 is not null && __1.id != row.StyleId) return;
            int column = Numbers.AbilityColumn((int)__0);
            if (column < 0) return;
            __result = row.Values[column];
            Stats.Hit();
        }
        catch (Exception e) { Stats.Fail(e); }
    }

    private static void ArcadeSlotValue(DomainArcadeCharacterSlot slot, int column, ref int result)
    {
        try
        {
            if (!CanChange || !Stats.Available || !HelperRuntime.Settings.StatsEnabled) return;
            if (!HelperRuntime.Bindings.TryGetValue(slot.Pointer.ToInt64(), out var row)) return;
            if (slot.card is null || slot.card.id != row.StyleId) return;
            result = row.Values[column];
            Stats.Hit();
        }
        catch (Exception e) { Stats.Fail(e); }
    }

    private static void ArcadeSlotPowerPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 2, ref __result);
    private static void ArcadeSlotDexterityPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 3, ref __result);
    private static void ArcadeSlotToughnessPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 4, ref __result);
    private static void ArcadeSlotSpiritPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 5, ref __result);
    private static void ArcadeSlotWisdomPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 6, ref __result);
    private static void ArcadeSlotLuckPostfix(DomainArcadeCharacterSlot __instance, ref int __result) => ArcadeSlotValue(__instance, 7, ref __result);

    private static void CostPostfix(BattleCharacterData __instance, ref int __result)
    {
        try
        {
            int natural = __result;
            if (!Diagnostics.IsReading && ReadOriginalDepth == 0) BattleTracker.ObserveContext();
            if (FreeSp && Player(__instance) is not null)
            {
                __result = 0;
                Sp.Hit();
            }
            Diagnostics.ObserveSpCost(__instance, natural, __result);
        }
        catch (Exception e) { Sp.Fail(e); }
    }

    private static void PreConsumePostfix(BattleCharacterData __instance)
    {
        try
        {
            if (!FreeSp || Player(__instance) is null) return;
            __instance.spToConsume = 0;
            __instance.expectedSp = __instance.sp;
            Sp.Hit();
        }
        catch (Exception e) { Sp.Fail(e); }
    }

    private static void ConsumePrefix(BattleCharacterData __instance, out SpSpend? __state)
    {
        __state = null;
        try
        {
            if (ReadOriginalDepth > 0 || !HelperRuntime.GameReady) return;
            __state = new SpSpend(__instance.isPlayer, __instance.spToConsume, __instance.sp, HelperRuntime.Settings.SpMode);
            if (FreeSp && Player(__instance) is not null)
            {
                __instance.spToConsume = 0;
                Sp.Hit();
            }
            __state.EffectiveCost = __instance.spToConsume;
        }
        catch (Exception e) { __state = null; Sp.Fail(e); }
    }

    private static void ConsumePostfix(BattleCharacterData __instance, SpSpend? __state)
    {
        if (__state is not null) Diagnostics.ObserveSpSpend(__instance, __state);
    }

    private static void MaxSpPostfix(BattlePlayerData __instance, ref int __result)
    {
        try { __result = Numbers.SpLimit(__result, __instance.isPlayer, OpeningSp, HelperRuntime.Settings.SpMode); }
        catch (Exception e) { Sp.Fail(e); }
    }

    private static void ResetXpPostfix(BattleCharacterData __instance)
    {
        try
        {
            if (!Diagnostics.IsReading && ReadOriginalDepth == 0) BattleTracker.ObserveContext();
            if (!OpeningSp) return;
            var player = Player(__instance);
            if (player is null) return;
            player.sp = 99;
            player.expectedSp = 99;
            Sp.Hit();
        }
        catch (Exception e) { Sp.Fail(e); }
    }

    internal static bool DungeonActive(DomainExpedition? expedition = null)
    {
        if (!CanChange || !Dungeon.Available || !HelperRuntime.Settings.Dungeon100) return false;
        var current = Domain.expedition?.current;
        return current is not null && current.state == fbschema.ExpeditionState.Playing && current.maxExpeditionCost >= 100 &&
               (expedition is null || expedition.Pointer == current.Pointer);
    }

    private static void DungeonConsumePrefix(DomainExpedition __instance, ref int __0, out DungeonSpend? __state)
    {
        __state = null;
        try
        {
            if (!DungeonActive(__instance)) return;
            var data = Lily.Master.UserData.Instance?.currentExpedition;
            if (data is null || data.id != __instance.id) return;
            __state = new DungeonSpend(data.cost, __0);
            if (data.cost != 100) data.setCost(100);
            __0 = 0;
            Dungeon.Hit();
        }
        catch (Exception e) { __state = null; Dungeon.Fail(e); }
    }

    private static void DungeonConsumePostfix(DomainExpedition __instance, DungeonSpend? __state)
    {
        if (__state is not null) Diagnostics.ObserveDungeonSpend(__instance, __state);
    }

    private static void DungeonSetPrefix(fbschema.UserCurrentExpedition __instance, ref int __0)
    {
        try
        {
            if (!DungeonActive() || __instance.state != fbschema.ExpeditionState.Playing) return;
            var currentData = Lily.Master.UserData.Instance?.currentExpedition;
            if (currentData is null || currentData.Pointer != __instance.Pointer) return;
            __0 = 100;
            Dungeon.Hit();
        }
        catch (Exception e) { Dungeon.Fail(e); }
    }

    internal static bool ArcadeActive(DomainArcadePartyStatus? party = null)
    {
        if (!CanChange || !Arcade.Available || !HelperRuntime.Settings.ArcadeUncapped) return false;
        var arcade = Domain.arcade;
        return arcade?.status is not null && arcade.status.state is fbschema.ArcadeState.Playing or fbschema.ArcadeState.Paused &&
               arcade.partyStatus is not null && (party is null || arcade.partyStatus.Pointer == party.Pointer);
    }

    private static void ArcadeParameterPostfix(DomainArcadePartyStatus __instance, int __0, AbilityType __1, bool __2, ref int __result)
    {
        try
        {
            int ability = (int)__1;
            if (!ArcadeActive(__instance) || !(Numbers.IsArcadeAttack(ability) || Numbers.IsArcadeDefense(ability))) return;
            int raw = Numbers.ArcadeParameter(__instance.CalculateBaseParameter(__0, __1), __instance.CalculateRateParameter(__1),
                __2 ? __instance.GetAbilityRateUpParameter(__1) : 0, __2 ? __instance.GetAbilityUpParameter(__1) : 0, __2);
            int naturalCap = Domain.arcade.status.stage.maxParameter;
            int natural = __result;
            if (__result != Math.Min(raw, naturalCap))
                throw new InvalidOperationException("原生计算与核对公式不一致，保留游戏原值");
            __result = HelperRuntime.Settings.ArcadeOverride
                ? Numbers.IsArcadeAttack(ability) ? HelperRuntime.Settings.ArcadePower : HelperRuntime.Settings.ArcadeEndurance
                : raw;
            Arcade.Hit();
            Diagnostics.ObserveArcade(ability, natural, raw, __result, naturalCap);
        }
        catch (Exception e) { Arcade.Fail(e); }
    }

    private static void ArcadeAttackPostfix(DomainArcadePartyStatus __instance, ref int __result)
    {
        try
        {
            if (!ArcadeActive(__instance)) return;
            __result = Numbers.Mean3(__instance.powerValue.value, __instance.dexterityValue.value, __instance.wisdomValue.value);
        }
        catch (Exception e) { Arcade.Fail(e); }
    }

    private static void ArcadeDefensePostfix(DomainArcadePartyStatus __instance, ref int __result)
    {
        try
        {
            if (!ArcadeActive(__instance)) return;
            __result = Numbers.Mean3(__instance.toughnessValue.value, __instance.spiritValue.value, __instance.luckValue.value);
        }
        catch (Exception e) { Arcade.Fail(e); }
    }
}
