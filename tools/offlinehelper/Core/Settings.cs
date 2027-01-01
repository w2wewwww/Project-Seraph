using System.Globalization;
using System.Security.Cryptography;
using System.Text.Json;
using System.Text.Json.Serialization;

namespace Seraph.OfflineHelper.Core;

public enum SpMode { Off, FreeSkills, Opening99 }

public sealed class StyleOverride
{
    public int DeckIndex { get; set; }
    public int Position { get; set; }
    public long StyleId { get; set; }
    public bool Enabled { get; set; }
    public int[] Values { get; set; } = new int[8];

    internal StyleOverride Clone() => new()
    {
        DeckIndex = DeckIndex,
        Position = Position,
        StyleId = StyleId,
        Enabled = Enabled,
        Values = (int[])Values.Clone()
    };
}

public sealed class HelperSettings
{
    public const int CurrentSchema = 2;
    public const int MaximumDecks = 24;
    public int SchemaVersion { get; set; } = CurrentSchema;
    public bool Enabled { get; set; } = true;
    public bool StatsEnabled { get; set; }
    public SpMode SpMode { get; set; }
    public bool Dungeon100 { get; set; }
    public bool ArcadeUncapped { get; set; }
    public bool ArcadeOverride { get; set; }
    public int ArcadePower { get; set; } = 1500;
    public int ArcadeEndurance { get; set; } = 1500;
    public StyleOverride[] Styles { get; set; } = Enumerable.Range(0, 6).Select(i => new StyleOverride { Position = i }).ToArray();

    public void DisableAll()
    {
        StatsEnabled = false;
        SpMode = SpMode.Off;
        Dungeon100 = false;
        ArcadeUncapped = false;
        ArcadeOverride = false;
    }

    internal bool Migrate(int deckIndex)
    {
        if (SchemaVersion != 1) return false;
        var rows = Styles.Select((row, index) =>
        {
            var copy = row.Clone();
            copy.DeckIndex = deckIndex;
            copy.Position = index;
            return copy;
        }).ToArray();
        Styles = rows;
        SchemaVersion = CurrentSchema;
        Validate();
        return true;
    }

    internal StyleOverride[] RowsForDeck(int deckIndex) => Styles.Where(row => row.DeckIndex == deckIndex).ToArray();

    internal void ReplaceDeck(int deckIndex, StyleOverride[] rows) => ReplaceDecks(new[] { deckIndex }, rows);

    internal void ReplaceDecks(int[] deckIndexes, StyleOverride[] rows)
    {
        var replaced = new HashSet<int>(deckIndexes);
        var merged = Styles.Where(row => !replaced.Contains(row.DeckIndex)).Concat(rows).ToArray();
        var previous = Styles;
        Styles = merged;
        try { Validate(); }
        catch { Styles = previous; throw; }
    }

    public void Validate()
    {
        if (SchemaVersion is not (1 or CurrentSchema)) throw new InvalidDataException("辅助配置版本不兼容");
        if (!Enum.IsDefined(typeof(SpMode), SpMode)) throw new InvalidDataException("SP 模式无效");
        if (Styles is null || Styles.Length < 6 || Styles.Length > 6 * MaximumDecks) throw new InvalidDataException("风格位置数量无效");
        if (SchemaVersion == 1 && Styles.Length != 6) throw new InvalidDataException("旧配置必须有六个风格位置");
        if (ArcadePower < 0 || ArcadePower > Numbers.MaxAttribute || ArcadeEndurance < 0 || ArcadeEndurance > Numbers.MaxAttribute)
            throw new InvalidDataException("力气和耐久应在 0 到 1000000 之间");
        if (SchemaVersion == CurrentSchema)
        {
            var decks = Styles.GroupBy(row => row?.DeckIndex ?? int.MinValue).ToArray();
            if (decks.Length > MaximumDecks) throw new InvalidDataException("队伍数量超过限制");
            foreach (var deck in decks)
            {
                if (deck.Count() != 6 || deck.Select(row => row!.Position).Distinct().Count() != 6)
                    throw new InvalidDataException("每支队伍必须有六个不同位置");
            }
        }
        var ids = new HashSet<(int Deck, long Style)>();
        foreach (var row in Styles)
        {
            if (row is null || row.StyleId < 0 || row.Values is null || row.Values.Length != 8)
                throw new InvalidDataException("风格属性配置无效");
            if (SchemaVersion == CurrentSchema && row.Position is < 0 or > 5) throw new InvalidDataException("风格位置无效");
            int deck = SchemaVersion == CurrentSchema ? row.DeckIndex : 0;
            if (row.StyleId != 0 && !ids.Add((deck, row.StyleId))) throw new InvalidDataException("同一队伍不能重复绑定同一风格");
            for (int i = 0; i < 8; i++)
            {
                int min = i < 2 && row.StyleId != 0 ? 1 : 0;
                if (row.Values[i] < min || row.Values[i] > (i < 2 ? Numbers.MaxGauge : Numbers.MaxAttribute))
                    throw new InvalidDataException($"第 {Array.IndexOf(Styles, row) + 1} 人的第 {i + 1} 项属性超出范围");
            }
            if (row.Enabled && row.StyleId == 0) throw new InvalidDataException("空位置不能启用");
        }
    }
}

public static class Numbers
{
    public const int MaxGauge = 10_000_000;
    public const int MaxAttribute = 1_000_000;

    public static bool TryEditorValue(string text, int column, out int value) =>
        int.TryParse(text, NumberStyles.None, CultureInfo.InvariantCulture, out value) &&
        value >= (column < 2 ? 1 : 0) && value <= (column < 2 ? MaxGauge : MaxAttribute);

    public static int AbilityColumn(int ability) => ability switch
    {
        1 => 0, 0 => 1, 3 => 2, 5 => 3, 8 => 4, 6 => 5, 4 => 6, 7 => 7, _ => -1
    };

    public static bool IsArcadeAttack(int ability) => ability is 3 or 4 or 5;
    public static bool IsArcadeDefense(int ability) => ability is 6 or 7 or 8;
    public static int Mean3(int a, int b, int c) => Saturate(((long)a + b + c) / 3);
    public static int Saturate(long value) => (int)Math.Clamp(value, int.MinValue, int.MaxValue);

    // The native method uses single precision followed by Math.Ceiling, then a
    // 64-bit enchant multiplier with integer truncation. Keep that order.
    public static int ArcadeParameter(int basis, int basePercent, int enchantPercent, int enchantFlat, bool includeAbility)
    {
        float ratio = (float)basePercent + 100f;
        float product = ratio * basis;
        float scaled = product / 100f;
        double ceiling = Math.Ceiling((double)scaled);
        long value = (long)Math.Clamp(ceiling, int.MinValue, int.MaxValue);
        if (includeAbility) value = value * (10_000L + enchantPercent) / 10_000L + enchantFlat;
        return Saturate(value);
    }

    // Preserve damage already taken and never revive a defeated/broken unit.
    public static long ScaleGauge(long current, long oldMax, long newMax)
    {
        if (current <= 0 || newMax <= 0) return 0;
        if (oldMax <= 0) return Math.Min(current, newMax);
        return Math.Max(1, (long)Math.Min(newMax, Math.Ceiling((double)current * newMax / oldMax)));
    }

    public static int SpLimit(int natural, bool isPlayer, bool allowed, SpMode mode) =>
        isPlayer && allowed && mode == SpMode.Opening99 ? Math.Max(natural, 99) : natural;
}

public sealed class SettingsStore
{
    private const int MaximumBytes = 64 * 1024;
    private string? _observed;
    private string? _readFailure;
    public static readonly JsonSerializerOptions JsonOptions = new()
    {
        WriteIndented = true,
        Converters = { new JsonStringEnumConverter() }
    };

    public string Path { get; }
    public SettingsStore(string path) => Path = System.IO.Path.GetFullPath(path);

    public HelperSettings Load(out string? error)
    {
        Read(out var settings, out error, force: true);
        return settings;
    }

    // Compare contents rather than timestamps: atomic replacements may have
    // identical file sizes and can happen within one filesystem clock tick.
    public bool TryReload(out HelperSettings settings, out string? error) => Read(out settings, out error);

    private bool Read(out HelperSettings settings, out string? error, bool force = false)
    {
        settings = new HelperSettings();
        error = null;
        try
        {
            byte[]? bytes = null;
            if (File.Exists(Path))
            {
                using var file = File.Open(Path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);
                if (file.Length > MaximumBytes)
                {
                    string tooLarge = $"oversized:{file.Length}:{File.GetLastWriteTimeUtc(Path).Ticks}";
                    if (!force && tooLarge == _observed) return false;
                    _observed = tooLarge;
                    throw new InvalidDataException("辅助配置超过 64 KiB");
                }
                using var buffer = new MemoryStream();
                var chunk = new byte[4096];
                int length;
                while ((length = file.Read(chunk, 0, chunk.Length)) > 0)
                {
                    if (buffer.Length + length > MaximumBytes) throw new InvalidDataException("辅助配置超过 64 KiB");
                    buffer.Write(chunk, 0, length);
                }
                bytes = buffer.ToArray();
            }
            string digest = bytes is null ? "missing" : Convert.ToHexString(SHA256.HashData(bytes));
            bool recovering = _readFailure is not null;
            _readFailure = null;
            if (!force && !recovering && digest == _observed) return false;
            _observed = digest;
            if (bytes is null) return true;
            settings = JsonSerializer.Deserialize<HelperSettings>(bytes, JsonOptions)
                ?? throw new InvalidDataException("辅助配置为空");
            settings.Validate();
            return true;
        }
        catch (Exception e) when (e is JsonException or IOException or InvalidDataException or UnauthorizedAccessException)
        {
            error = e.Message;
            // Preserve the original file until the user explicitly saves.
            settings = new HelperSettings();
            if (e is IOException or UnauthorizedAccessException)
            {
                string failure = e.GetType().Name + ": " + e.Message;
                if (!force && _readFailure == failure) return false;
                _readFailure = failure;
            }
            return true;
        }
    }

    public void Save(HelperSettings settings)
    {
        settings.Validate();
        Directory.CreateDirectory(System.IO.Path.GetDirectoryName(Path)!);
        string temporary = Path + ".new";
        byte[] bytes = JsonSerializer.SerializeToUtf8Bytes(settings, JsonOptions);
        File.WriteAllBytes(temporary, bytes);
        if (File.Exists(Path)) File.Replace(temporary, Path, Path + ".previous");
        else File.Move(temporary, Path);
        _observed = Convert.ToHexString(SHA256.HashData(bytes));
    }
}
