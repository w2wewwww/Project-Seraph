using System.Net;
using System.Text.Json;

namespace Seraph.OfflineHelper.Core;

public readonly record struct LocalProfile(bool Enabled, string ApiBase);

public static class OfflinePolicy
{
    public static bool Allows(LocalProfile profile, string? runtimeBase)
    {
        if (!profile.Enabled || !TryLocalUri(profile.ApiBase, out var configured) || !TryLocalUri(runtimeBase, out var actual)) return false;
        return string.Equals(configured!.Scheme, actual!.Scheme, StringComparison.OrdinalIgnoreCase) &&
               string.Equals(configured.Host, actual.Host, StringComparison.OrdinalIgnoreCase) && configured.Port == actual.Port;
    }

    private static bool TryLocalUri(string? text, out Uri? uri)
    {
        uri = null;
        if (!Uri.TryCreate(text, UriKind.Absolute, out var parsed) || parsed.Scheme is not ("http" or "https") ||
            parsed.UserInfo.Length != 0 || parsed.Query.Length != 0 || parsed.Fragment.Length != 0) return false;
        bool local = parsed.Host.Equals("localhost", StringComparison.OrdinalIgnoreCase) ||
                     IPAddress.TryParse(parsed.Host.Trim('[', ']'), out var ip) && IPAddress.IsLoopback(ip);
        if (!local) return false;
        uri = parsed;
        return true;
    }

    // Read only [lilypad]. Comments and other profiles must never enable a cheat.
    public static LocalProfile ParseProfile(string text)
    {
        bool inSection = false, enabled = false, seenEnable = false, seenBase = false;
        string apiBase = "";
        foreach (string raw in text.Split('\n'))
        {
            string line = StripComment(raw).Trim();
            if (line.StartsWith('[')) { inSection = line == "[lilypad]"; continue; }
            if (!inSection) continue;
            int separator = line.IndexOf('=');
            if (separator < 0) continue;
            string key = line[..separator].Trim(), value = line[(separator + 1)..].Trim();
            if (key == "enable")
            {
                if (seenEnable || value is not ("true" or "false")) return default;
                seenEnable = true;
                enabled = value == "true";
            }
            else if (key == "api_base")
            {
                if (seenBase) return default;
                seenBase = true;
                try
                {
                    apiBase = value.StartsWith('"') ? JsonSerializer.Deserialize<string>(value) ?? "" :
                        value.Length >= 2 && value[0] == '\'' && value[^1] == '\'' ? value[1..^1] : "";
                }
                catch (JsonException) { return default; }
            }
        }
        return new LocalProfile(enabled && seenEnable && seenBase, apiBase);
    }

    private static string StripComment(string line)
    {
        char quote = '\0';
        bool escaped = false;
        for (int i = 0; i < line.Length; i++)
        {
            char c = line[i];
            if (quote == '"' && c == '\\' && !escaped) { escaped = true; continue; }
            if ((c == '"' || c == '\'') && !escaped)
            {
                if (quote == '\0') quote = c;
                else if (quote == c) quote = '\0';
            }
            if (c == '#' && quote == '\0') return line[..i];
            escaped = false;
        }
        return line;
    }
}

public readonly record struct SlotIdentity(long Pointer, int DeckIndex, long StyleId);
public readonly record struct PositionedSlot(SlotIdentity Identity, int Position);

public static class FormationResolver
{
    public static PositionedSlot[] Select(IEnumerable<PositionedSlot> candidates, IReadOnlySet<long> currentPlayers) => candidates
        .Where(x => x.Position is >= 0 and < 6 && x.Identity.Pointer != 0 && x.Identity.StyleId > 0 && currentPlayers.Contains(x.Identity.Pointer))
        .Distinct()
        .GroupBy(x => x.Position)
        // A repeated position is ambiguous; do not choose a standby unit by order.
        .Where(group => group.Count() == 1)
        .Select(group => group.Single())
        .OrderBy(x => x.Position)
        .ToArray();
}

public static class BindingResolver
{
    public static Dictionary<long, StyleOverride> Resolve(StyleOverride[] rows, IReadOnlyList<SlotIdentity> current)
    {
        var map = new Dictionary<long, StyleOverride>();
        foreach (var row in rows.Where(x => x.Enabled && x.StyleId > 0))
        {
            var matches = current.Where(x => x.DeckIndex == row.DeckIndex && x.StyleId == row.StyleId && x.Pointer != 0).ToArray();
            // Ambiguity is scoped to one deck; the same style in another deck is independent.
            if (matches.Length == 1) map[matches[0].Pointer] = row;
        }
        return map;
    }
}
