using System.Text.Json;
using BepInEx;
using Lily;
using Lily.Battle;
using Seraph.OfflineHelper.Core;

namespace Seraph.OfflineHelper;

internal sealed class SpSpend
{
    internal bool IsPlayer { get; }
    internal int NaturalCost { get; }
    internal int SpBefore { get; }
    internal SpMode Mode { get; }
    internal int EffectiveCost { get; set; }
    internal SpSpend(bool isPlayer, int cost, int before, SpMode mode) => (IsPlayer, NaturalCost, SpBefore, Mode) = (isPlayer, cost, before, mode);
}

internal sealed record DungeonSpend(int Before, int RequestedCost);
internal sealed record SpObservation(long Id, DateTime Utc, string Operation, bool IsPlayer, SpMode Mode,
    int NaturalCost, int EffectiveCost, int SpBefore, int SpAfter);
internal sealed record DungeonObservation(long Id, DateTime Utc, int Before, int RequestedCost, int EffectiveCost, int After);
internal sealed record ArcadeObservation(DateTime Utc, int Ability, int Natural, int Uncapped, int Effective, int NaturalCap);

// A bounded local readout, with no listener, arbitrary commands, account IDs,
// authentication material, or complete save data. Diagnostic reads are counted
// separately from hooks triggered by normal gameplay.
internal static class Diagnostics
{
    [ThreadStatic] private static int _readDepth;
    internal static bool IsReading => _readDepth > 0;
    private static readonly object Sync = new();
    private static readonly Queue<SpObservation> SpEvents = new();
    private static readonly Dictionary<int, ArcadeObservation> ArcadeEvents = new();
    private static readonly Queue<object> ArcadeBattles = new();
    private static DungeonObservation? _lastDungeon;
    private static long _eventId;
    private static DateTime _nextWrite;
    private static string _lastError = "";
    internal static string StatePath => Path.Combine(Paths.ConfigPath, "seraph.offlinehelper.state.json");

    internal static void ObserveSpCost(BattleCharacterData data, int natural, int effective)
    {
        if (IsReading || Hooks.ReadOriginalDepth > 0 || !HelperRuntime.GameReady) return;
        try { RecordSp("skill-cost", data.isPlayer, HelperRuntime.Settings.SpMode, natural, effective, data.sp, data.sp); }
        catch { }
    }

    internal static void ObserveSpSpend(BattleCharacterData data, SpSpend spend)
    {
        if (IsReading) return;
        try { RecordSp("consume", spend.IsPlayer, spend.Mode, spend.NaturalCost, spend.EffectiveCost, spend.SpBefore, data.sp); }
        catch { }
    }

    private static void RecordSp(string operation, bool player, SpMode mode, int natural, int effective, int before, int after)
    {
        lock (Sync)
        {
            SpEvents.Enqueue(new SpObservation(++_eventId, DateTime.UtcNow, operation, player, mode, natural, effective, before, after));
            while (SpEvents.Count > 24) SpEvents.Dequeue();
        }
    }

    internal static void ObserveDungeonSpend(DomainExpedition expedition, DungeonSpend spend)
    {
        if (IsReading) return;
        try
        {
            int after = expedition.cost;
            lock (Sync) _lastDungeon = new DungeonObservation(++_eventId, DateTime.UtcNow, spend.Before, spend.RequestedCost, 0, after);
        }
        catch { }
    }

    internal static void ObserveArcade(int ability, int natural, int raw, int effective, int cap)
    {
        if (IsReading) return;
        lock (Sync) ArcadeEvents[ability] = new ArcadeObservation(DateTime.UtcNow, ability, natural, raw, effective, cap);
    }

    internal static void RecordArcadeBattle(string phase)
    {
        if (IsReading || !BattleTracker.IsArcadeBattle || Hooks.ReadOriginalDepth > 0) return;
        try
        {
            var players = BattleTracker.Snapshots.Where(BattleTracker.IsCurrent).OrderBy(x => x.InitialPosition).ToArray();
            if (players.Length == 0 || !players.Any(x => x.ArcadeApplied)) return;
            var entry = new
            {
                Utc = DateTime.UtcNow,
                Phase = phase,
                Context = BattleTracker.Context,
                Players = players.Select(snapshot => new { Position = snapshot.InitialPosition, DeckIndex = snapshot.Player.domainSlot.deckIndex, snapshot.StyleId,
                    Original = snapshot.Natural, Effective = snapshot.ReadBase(), snapshot.ArcadeApplied }).ToArray()
            };
            lock (Sync) { ArcadeBattles.Enqueue(entry); while (ArcadeBattles.Count > 8) ArcadeBattles.Dequeue(); }
        }
        catch { }
    }

    internal static void Tick(bool stopped = false)
    {
        if (!stopped && DateTime.UtcNow < _nextWrite) return;
        _nextWrite = DateTime.UtcNow.AddSeconds(1);
        try
        {
            byte[] bytes = JsonSerializer.SerializeToUtf8Bytes(ReadState(stopped), SettingsStore.JsonOptions);
            string temporary = StatePath + ".new";
            Directory.CreateDirectory(Paths.ConfigPath);
            File.WriteAllBytes(temporary, bytes);
            if (File.Exists(StatePath)) File.Replace(temporary, StatePath, null);
            else File.Move(temporary, StatePath);
            _lastError = "";
        }
        catch (Exception e)
        {
            string key = e.GetType().Name + ": " + e.Message;
            if (_lastError == key) return;
            _lastError = key;
            HelperRuntime.Log.LogWarning("辅助状态记录失败：" + key);
        }
    }

    private static object ReadState(bool stopped)
    {
        _readDepth++;
        try
        {
            var features = new[] { Hooks.Core, Hooks.Party, Hooks.Stats, Hooks.Sp, Hooks.Dungeon, Hooks.Arcade };
            var members = stopped ? Array.Empty<Member>() : HelperRuntime.Members;
            var team = members.Select(member => new
            {
                member.Position,
                member.DeckIndex,
                member.StyleId,
                member.Name,
                Original = HelperRuntime.ReadValues(member.Slot, true),
                Effective = HelperRuntime.ReadValues(member.Slot, false),
                Bound = HelperRuntime.Bindings.ContainsKey(member.Slot.Pointer.ToInt64())
            }).ToArray();
            var battle = stopped ? Array.Empty<object>() : BattleTracker.Snapshots.OrderBy(x => x.InitialPosition).Select(snapshot => (object)new
            {
                Position = snapshot.InitialPosition,
                DeckIndex = snapshot.Player.domainSlot.deckIndex,
                snapshot.StyleId,
                CurrentTeam = BattleTracker.IsCurrent(snapshot),
                snapshot.ArcadeApplied,
                Original = snapshot.Natural,
                Effective = snapshot.ReadBase(),
                Hp = snapshot.Player.hp,
                MaxHp = snapshot.Player.maxHp,
                Dp = snapshot.Player.dp,
                MaxDp = snapshot.Player.maxDp,
                Sp = snapshot.Player.sp,
                ExpectedSp = snapshot.Player.expectedSp,
                MaxSp = snapshot.Player.maxSp,
                InitialSp = snapshot.Player._initialSp_k__BackingField,
                SpToConsume = snapshot.Player.spToConsume
            }).ToArray();
            object? dungeon = null, arcade = null;
            if (!stopped && HelperRuntime.GameReady)
            {
                var expedition = Domain.expedition?.current;
                if (expedition is not null && expedition.state == fbschema.ExpeditionState.Playing)
                    dungeon = new { Cost = expedition.cost, Maximum = expedition.maxExpeditionCost, Active = Hooks.DungeonActive(expedition) };
                var simulation = Domain.arcade;
                if (simulation?.status is not null && simulation.status.state is fbschema.ArcadeState.Playing or fbschema.ArcadeState.Paused && simulation.partyStatus is not null)
                {
                    var party = simulation.partyStatus;
                    int power, endurance;
                    Hooks.ReadOriginalDepth++;
                    try
                    {
                        party.ResetCache();
                        power = party.attackParameter;
                        endurance = party.defenseParameter;
                    }
                    finally
                    {
                        try { party.ResetCache(); }
                        finally { Hooks.ReadOriginalDepth--; }
                    }
                    arcade = new
                    {
                        OriginalPower = power,
                        OriginalEndurance = endurance,
                        Power = party.attackParameter,
                        Endurance = party.defenseParameter,
                        Active = Hooks.ArcadeActive(party)
                    };
                }
            }
            SpObservation[] sp;
            ArcadeObservation[] formulas;
            object[] arcadeBattles;
            DungeonObservation? dungeonMovement;
            lock (Sync) { sp = SpEvents.ToArray(); formulas = ArcadeEvents.Values.OrderBy(x => x.Ability).ToArray(); dungeonMovement = _lastDungeon; arcadeBattles = ArcadeBattles.ToArray(); }
            return new
            {
                SchemaVersion = 2,
                Version = OfflineHelperPlugin.HelperVersion,
                ProcessId = Environment.ProcessId,
                UpdatedUtc = DateTime.UtcNow,
                Running = !stopped,
                HelperRuntime.GameReady,
                LocalAllowed = !stopped && RuntimeGate.Allowed,
                GateReason = RuntimeGate.Reason,
                HelperRuntime.Revision,
                Settings = new { HelperRuntime.Settings.Enabled, HelperRuntime.Settings.StatsEnabled, HelperRuntime.Settings.SpMode,
                    HelperRuntime.Settings.Dungeon100, HelperRuntime.Settings.ArcadeUncapped, HelperRuntime.Settings.ArcadeOverride,
                    HelperRuntime.Settings.ArcadePower, HelperRuntime.Settings.ArcadeEndurance },
                Features = features.Select(feature => new { feature.Name, feature.Available, GameplayHits = feature.Hits, feature.DiagnosticHits, feature.Detail }).ToArray(),
                Team = team,
                Decks = stopped ? Array.Empty<DeckInfo>() : HelperRuntime.Decks,
                BattleContext = BattleTracker.Context,
                Battle = battle,
                Dungeon = dungeon,
                Arcade = arcade,
                SpEvents = sp,
                DungeonMovement = dungeonMovement,
                ArcadeFormulas = formulas,
                ArcadeBattles = arcadeBattles
            };
        }
        finally { _readDepth--; }
    }
}
