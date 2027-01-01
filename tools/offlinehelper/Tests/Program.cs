using Seraph.OfflineHelper;
using Seraph.OfflineHelper.Core;

int count = 0;
void Check(string name, Action test)
{
    test();
    count++;
    Console.WriteLine("PASS " + name);
}
void Assert(bool condition, string message = "Assertion failed") { if (!condition) throw new Exception(message); }
void Throws(Action action) { try { action(); } catch (InvalidDataException) { return; } throw new Exception("Expected validation failure"); }

Check("all game-changing features default off", () =>
{
    var s = new HelperSettings(); s.Validate();
    Assert(!s.StatsEnabled && s.SpMode == SpMode.Off && !s.Dungeon100 && !s.ArcadeUncapped && !s.ArcadeOverride);
});
Check("only enabled lilypad section authorizes local mode", () =>
{
    var p = OfflinePolicy.ParseProfile("# api_base = \"http://127.0.0.1:8443/\"\n[steam]\nenable=true\n[lilypad]\nenable=true # local\napi_base='http://127.0.0.1:8443/'\n[lilypad.report]\nenable=false");
    Assert(OfflinePolicy.Allows(p, "http://127.0.0.1:8443/"));
    Assert(!OfflinePolicy.Allows(OfflinePolicy.ParseProfile("[steam]\nenable=true\napi_base=\"http://127.0.0.1:8443/\""), "http://127.0.0.1:8443/"));
});
Check("effective remote origin and changed local port stop changes", () =>
{
    var p = new LocalProfile(true, "http://127.0.0.1:8443/");
    Assert(!OfflinePolicy.Allows(p, "https://api.example.com/"));
    Assert(!OfflinePolicy.Allows(p, "http://127.0.0.1:8444/"));
    Assert(!OfflinePolicy.Allows(p, null));
    Assert(!OfflinePolicy.Allows(new LocalProfile(false, p.ApiBase), p.ApiBase));
});
Check("URI spoofing and duplicate configuration fail closed", () =>
{
    foreach (var uri in new[] { "http://127.0.0.1.example.com/", "http://127.0.0.1@evil.example/", "http://example.com/?local=127.0.0.1", "file://localhost/a", "http://127.0.0.1/#local" })
        Assert(!OfflinePolicy.Allows(new LocalProfile(true, uri), uri));
    var p = OfflinePolicy.ParseProfile("[lilypad]\nenable=true\nenable=false\napi_base=\"http://localhost/\"");
    Assert(!p.Enabled);
    Assert(OfflinePolicy.Allows(new LocalProfile(true, "http://[::1]:8443/"), "http://[::1]:8443/"));
});
Check("client updates preserve helper settings while local and manual gates remain effective", () =>
{
    string dir = Path.Combine(Path.GetTempPath(), "seraph-offlinehelper-update-" + Guid.NewGuid().ToString("N"));
    string profileDir = Path.Combine(dir, "clientpatch");
    string profilePath = Path.Combine(profileDir, "clientpatch.toml");
    string assemblyPath = Path.Combine(dir, "GameAssembly.dll");
    Directory.CreateDirectory(profileDir);
    try
    {
        BepInEx.Paths.GameRootPath = dir;
        const string local = "http://127.0.0.1:8443/";
        File.WriteAllText(profilePath, "[lilypad]\nenable=true\napi_base=\"" + local + "\"\n");
        File.WriteAllText(assemblyPath, "old client build");
        var settings = new HelperSettings { StatsEnabled = true, SpMode = SpMode.Opening99, Dungeon100 = true };
        HelperRuntime.Settings = settings;
        HTTPComm.UWRServerRequest.BaseUri = local;
        RuntimeGate.Initialize();
        RuntimeGate.Tick();
        Assert(RuntimeGate.Allowed, "A client fingerprint must not disable local helper access");

        File.WriteAllText(assemblyPath, "updated client build with different contents and size");
        RuntimeGate.Initialize();
        RuntimeGate.Tick();
        Assert(RuntimeGate.Allowed && ReferenceEquals(HelperRuntime.Settings, settings));
        Assert(settings.Enabled && settings.StatsEnabled && settings.SpMode == SpMode.Opening99 && settings.Dungeon100);

        HTTPComm.UWRServerRequest.BaseUri = "https://api.example.com/";
        Assert(!RuntimeGate.Allowed);
        HTTPComm.UWRServerRequest.BaseUri = "http://127.0.0.1:8444/";
        Assert(!RuntimeGate.Allowed);
        HTTPComm.UWRServerRequest.BaseUri = local;
        Assert(RuntimeGate.Allowed);
        settings.Enabled = false;
        Assert(!RuntimeGate.Allowed);
        settings.Enabled = true;
        Assert(RuntimeGate.Allowed);

        File.WriteAllText(profilePath, "[lilypad]\nenable=false\napi_base=\"" + local + "\"\n");
        RuntimeGate.Initialize();
        RuntimeGate.Tick();
        Assert(!RuntimeGate.Allowed);
    }
    finally
    {
        HTTPComm.UWRServerRequest.BaseUri = null;
        HelperRuntime.Settings = new();
        RuntimeGate.Initialize();
        foreach (string file in new[] { profilePath, assemblyPath }) if (File.Exists(file)) File.Delete(file);
        Directory.Delete(profileDir);
        Directory.Delete(dir);
    }
});
Check("all eight attributes map to correct game abilities", () =>
{
    Assert(new[] { 1, 0, 3, 5, 8, 6, 4, 7 }.Select(Numbers.AbilityColumn).SequenceEqual(Enumerable.Range(0, 8)));
    Assert(Numbers.AbilityColumn(2) == -1 && Numbers.AbilityColumn(10) == -1);
});
Check("style follows formation swap without transferring to replacement", () =>
{
    var row = new StyleOverride { DeckIndex = 0, StyleId = 1001, Enabled = true };
    var map = BindingResolver.Resolve(new[] { row }, new[] { new SlotIdentity(20, 0, 2002), new SlotIdentity(10, 0, 1001) });
    Assert(map.Count == 1 && map[10] == row && !map.ContainsKey(20));
    Assert(BindingResolver.Resolve(new[] { row }, new[] { new SlotIdentity(10, 0, 2002) }).Count == 0);
});
Check("unbound duplicate and disabled style cannot affect another slot", () =>
{
    var row = new StyleOverride { DeckIndex = 0, StyleId = 1001, Enabled = true };
    Assert(BindingResolver.Resolve(new[] { row }, new[] { new SlotIdentity(10, 0, 1001), new SlotIdentity(20, 0, 1001) }).Count == 0);
    row.Enabled = false;
    Assert(BindingResolver.Resolve(new[] { row }, new[] { new SlotIdentity(10, 0, 1001) }).Count == 0);
});
Check("same style in different decks binds independently", () =>
{
    var first = new StyleOverride { DeckIndex = -10, Position = 0, StyleId = 1001, Enabled = true, Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 } };
    var second = new StyleOverride { DeckIndex = -11, Position = 0, StyleId = 1001, Enabled = true, Values = new[] { 6000, 3000, 200, 200, 200, 200, 200, 200 } };
    var map = BindingResolver.Resolve(new[] { first, second }, new[] { new SlotIdentity(10, -10, 1001), new SlotIdentity(20, -11, 1001) });
    Assert(map.Count == 2 && map[10] == first && map[20] == second);
    Assert(BindingResolver.Resolve(new[] { first, second }, new[] { new SlotIdentity(10, -12, 1001) }).Count == 0);
});
Check("multi-deck settings preserve per-deck rows and reject ambiguous duplicates", () =>
{
    var s = new HelperSettings();
    s.Styles = Enumerable.Range(0, 12).Select(i => new StyleOverride
    {
        DeckIndex = i < 6 ? -10 : -11,
        Position = i % 6,
        StyleId = i % 6 == 0 ? 1001 : 0,
        Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 }
    }).ToArray();
    s.Validate();
    s.Styles[6].StyleId = 1001;
    s.Validate();
    s.Styles[1].StyleId = 1001;
    Throws(s.Validate);
});
Check("empty positions do not make a partial formation ambiguous", () =>
{
    var rows = Enumerable.Range(0, 6).Select(position => new StyleOverride
    {
        DeckIndex = -10,
        Position = position,
        StyleId = position == 2 ? 1001 : 0,
        Enabled = position == 2,
        Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 }
    }).ToArray();
    var settings = new HelperSettings { Styles = rows };
    settings.Validate();
    var current = Enumerable.Range(0, 6).Select(position => new SlotIdentity(position + 1, -10, position == 2 ? 1001 : 0)).ToArray();
    var map = BindingResolver.Resolve(rows, current);
    Assert(map.Count == 1 && map[3].StyleId == 1001);
});
Check("bulk deck replacement preserves rows outside the captured scope", () =>
{
    var settings = new HelperSettings();
    var hidden = settings.Styles.Select(row =>
    {
        row.DeckIndex = -35;
        row.StyleId = 2000 + row.Position;
        row.Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 };
        return row;
    }).ToArray();
    settings.Styles = hidden;
    var captured = Enumerable.Range(0, 12).Select(i => new StyleOverride
    {
        DeckIndex = i < 6 ? -10 : -11,
        Position = i % 6,
        StyleId = i % 6 == 0 ? 1001 : 0,
        Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 }
    }).ToArray();
    settings.ReplaceDecks(new[] { -10, -11 }, captured);
    Assert(settings.Styles.Length == 18 && settings.RowsForDeck(-35).SequenceEqual(hidden));
    Assert(settings.RowsForDeck(-10).SequenceEqual(captured.Take(6)) && settings.RowsForDeck(-11).SequenceEqual(captured.Skip(6)));
    var before = settings.Styles;
    Throws(() => settings.ReplaceDecks(Enumerable.Range(0, 24).ToArray(), Enumerable.Range(0, 144).Select(i => new StyleOverride
    {
        DeckIndex = i / 6,
        Position = i % 6,
        Values = new int[8]
    }).ToArray()));
    Assert(settings.Styles.SequenceEqual(before));
});
Check("legacy settings migrate to one explicit deck without enabling rows", () =>
{
    var s = new HelperSettings { SchemaVersion = 1, StatsEnabled = false };
    s.Styles[2].StyleId = 1001;
    s.Styles[2].Enabled = true;
    s.Styles[2].Values = new[] { 5000, 2000, 100, 100, 100, 100, 100, 100 };
    Assert(s.Migrate(-11));
    Assert(s.SchemaVersion == HelperSettings.CurrentSchema && s.Styles.All(x => x.DeckIndex == -11));
    Assert(s.Styles[2].Position == 2 && s.Styles[2].Enabled && s.Styles[2].Values[0] == 5000);
    Assert(!s.Migrate(-11));
    s.Validate();
});
Check("current battle list excludes standby units sharing positions", () =>
{
    var candidates = new[]
    {
        new PositionedSlot(new SlotIdentity(10, 0, 1001), 0),
        new PositionedSlot(new SlotIdentity(20, 0, 2001), 0),
        new PositionedSlot(new SlotIdentity(11, 0, 1002), 1),
        new PositionedSlot(new SlotIdentity(21, 0, 2002), 1),
        new PositionedSlot(new SlotIdentity(22, 0, 2003), 7)
    };
    Assert(FormationResolver.Select(candidates, new HashSet<long> { 10, 11 }).Select(x => x.Identity.StyleId).SequenceEqual(new long[] { 1001, 1002 }));
    Assert(FormationResolver.Select(candidates, new HashSet<long> { 20, 21, 22 }).Select(x => x.Identity.StyleId).SequenceEqual(new long[] { 2001, 2002 }));
    Assert(FormationResolver.Select(candidates, new HashSet<long> { 10, 20, 11 }).Select(x => x.Position).SequenceEqual(new[] { 1 }));
    Assert(FormationResolver.Select(candidates, new HashSet<long>()).Length == 0);
});
Check("editor rejects partial negative overflow and out-of-range input", () =>
{
    foreach (var text in new[] { "", "-1", "1.5", "99x", "10000001", "21474836480" }) Assert(!Numbers.TryEditorValue(text, 0, out _));
    Assert(!Numbers.TryEditorValue("0", 0, out _));
    Assert(Numbers.TryEditorValue("0", 2, out _));
    Assert(Numbers.TryEditorValue("10000000", 0, out _));
    Assert(!Numbers.TryEditorValue("1000001", 2, out _));
});
Check("HP DP edits preserve damage and do not revive", () =>
{
    Assert(Numbers.ScaleGauge(50, 100, 1000) == 500);
    Assert(Numbers.ScaleGauge(500, 1000, 100) == 50);
    Assert(Numbers.ScaleGauge(0, 100, 1000) == 0);
    Assert(Numbers.ScaleGauge(1, 1000, 100) == 1);
    Assert(Numbers.ScaleGauge(100, 100, 1000) == 1000);
});
Check("opening SP expands only player limit and can be disabled", () =>
{
    Assert(Numbers.SpLimit(20, true, true, SpMode.Opening99) == 99);
    Assert(Numbers.SpLimit(120, true, true, SpMode.Opening99) == 120);
    Assert(Numbers.SpLimit(20, false, true, SpMode.Opening99) == 20);
    Assert(Numbers.SpLimit(20, true, false, SpMode.Opening99) == 20);
    Assert(Numbers.SpLimit(20, true, true, SpMode.FreeSkills) == 20);
});
Check("simulation removes 999 and preserves native rounding/enchant order", () =>
{
    Assert(Numbers.ArcadeParameter(1200, 0, 0, 0, true) == 1200);
    Assert(Numbers.ArcadeParameter(101, 5, 0, 0, false) == 107);
    Assert(Numbers.ArcadeParameter(101, 5, 500, 10, true) == 122);
    Assert(Numbers.ArcadeParameter(101, 5, 500, 10, false) == 107);
    Assert(Numbers.ArcadeParameter(1000, 0, -5000, -10, true) == 490);
});
Check("simulation averages avoid integer overflow", () =>
{
    Assert(Numbers.Mean3(1500, 1800, 2100) == 1800);
    Assert(Numbers.Mean3(int.MaxValue, int.MaxValue, int.MaxValue) == int.MaxValue);
    Assert(Numbers.ArcadeParameter(int.MaxValue, 1000000, int.MaxValue, int.MaxValue, true) == int.MaxValue);
    Assert(Numbers.IsArcadeAttack(3) && !Numbers.IsArcadeAttack(6));
    Assert(Numbers.IsArcadeDefense(8) && !Numbers.IsArcadeDefense(0));
});
Check("malformed settings cannot enable invalid or duplicate slots", () =>
{
    var s = new HelperSettings(); s.Styles[0].Enabled = true; Throws(s.Validate);
    s = new HelperSettings(); s.Styles[0].StyleId = 10; s.Styles[1].StyleId = 10; Throws(s.Validate);
    s = new HelperSettings(); s.SchemaVersion = 900; Throws(s.Validate);
    s = new HelperSettings(); s.SpMode = (SpMode)999; Throws(s.Validate);
});
Check("settings save is recoverable and corrupted original is retained", () =>
{
    string dir = Path.Combine(Path.GetTempPath(), "seraph-offlinehelper-tests-" + Guid.NewGuid().ToString("N"));
    Directory.CreateDirectory(dir);
    string path = Path.Combine(dir, "helper.json");
    try
    {
        var store = new SettingsStore(path);
        var s = new HelperSettings { Dungeon100 = true };
        store.Save(s);
        s.Dungeon100 = false; s.SpMode = SpMode.Opening99; store.Save(s);
        Assert(File.Exists(path + ".previous"));
        Assert(store.Load(out var error).SpMode == SpMode.Opening99 && error is null);
        File.WriteAllText(path, "{invalid");
        var safe = store.Load(out error);
        Assert(error is not null && safe.SpMode == SpMode.Off && !safe.Dungeon100 && File.ReadAllText(path) == "{invalid");
    }
    finally
    {
        // Every deleted path is an exact file owned by this test; no recursion.
        foreach (string file in new[] { path, path + ".previous", path + ".new" }) if (File.Exists(file)) File.Delete(file);
        Directory.Delete(dir);
    }
});
Check("config reload observes same-size replacements and fails closed once", () =>
{
    string dir = Path.Combine(Path.GetTempPath(), "seraph-offlinehelper-reload-" + Guid.NewGuid().ToString("N"));
    Directory.CreateDirectory(dir);
    string path = Path.Combine(dir, "helper.json");
    try
    {
        var store = new SettingsStore(path);
        store.Load(out _);
        Assert(!store.TryReload(out _, out _));
        var settings = new HelperSettings { ArcadePower = 1500 };
        store.Save(settings);
        Assert(!store.TryReload(out _, out _));
        string before = File.ReadAllText(path);
        DateTime timestamp = File.GetLastWriteTimeUtc(path);
        File.WriteAllText(path, before.Replace("1500", "2500"));
        File.SetLastWriteTimeUtc(path, timestamp);
        Assert(store.TryReload(out var reloaded, out var error) && error is null && reloaded.ArcadePower == 2500);
        Assert(!store.TryReload(out _, out _));
        File.WriteAllText(path, "{invalid");
        Assert(store.TryReload(out reloaded, out error) && error is not null && reloaded.SpMode == SpMode.Off);
        Assert(!store.TryReload(out _, out _));
        File.WriteAllText(path, new string('x', 65537));
        Assert(store.TryReload(out reloaded, out error) && error is not null && !reloaded.StatsEnabled);
        Assert(!store.TryReload(out _, out _));
        File.Delete(path);
        Assert(store.TryReload(out _, out error) && error is null);
        Assert(!store.TryReload(out _, out _));
    }
    finally
    {
        foreach (string file in new[] { path, path + ".previous", path + ".new" }) if (File.Exists(file)) File.Delete(file);
        Directory.Delete(dir);
    }
});
Check("empty deck capture keeps all six explicit positions", () =>
{
    var rows = Enumerable.Range(0, 6).Select(position => new StyleOverride { DeckIndex = -10, Position = position }).ToArray();
    var settings = new HelperSettings { Styles = rows };
    settings.Validate();
    Assert(rows.Length == 6 && rows.All(row => row.StyleId == 0 && !row.Enabled && row.Position >= 0 && row.Position <= 5));
});
Console.WriteLine($"{count} behavioral checks passed; these are not live game tests.");
