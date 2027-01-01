using System;
using System.Collections.Generic;
using System.Globalization;
using System.Linq;
using System.Text.Json;

namespace Seraph.ShopFix
{
    // Immutable schedule policy shared by the plugin and its regression harness.
    // Unknown identities preserve the native game's verdict. Known shop time
    // gates also use the independent official schedule in automatic mode.
    internal sealed class ExchangeSchedule
    {
        internal sealed class Rule
        {
            internal readonly string Mode;
            internal readonly long Open;
            internal readonly long Close;
            internal readonly bool HasOpen;
            internal readonly bool HasClose;
            private readonly bool _automaticOpen;

            internal Rule(string mode, string openAt, string closeAt)
            {
                if (mode != "open" && mode != "closed" && mode != "window")
                    throw new JsonException("Unknown exchange schedule mode");
                Mode = mode;
                HasOpen = !string.IsNullOrEmpty(openAt);
                HasClose = !string.IsNullOrEmpty(closeAt);
                if (mode != "window" && (HasOpen || HasClose))
                    throw new JsonException("Only windows carry time bounds");
                if (mode == "window" && !HasOpen && !HasClose)
                    throw new JsonException("Exchange window has no bounds");
                Open = HasOpen ? ParseJst(openAt) : 0;
                Close = HasClose ? ParseJst(closeAt) : 0;
                if (HasOpen && HasClose && Close < Open)
                    throw new JsonException("Exchange window is reversed");
            }

            private Rule(long open, long close, bool found, bool automaticOpen)
            {
                Mode = "auto"; Open = open; Close = close;
                HasOpen = open != 0; HasClose = close != 0;
                _automaticOpen = found && automaticOpen;
            }

            internal static Rule Official(JsonElement row)
            {
                var window = row.GetProperty("officialWindow");
                return new Rule(window.GetProperty("openUnix").GetInt64(), window.GetProperty("closeUnix").GetInt64(),
                    window.GetProperty("found").GetBoolean(), row.GetProperty("officialOpen").GetBoolean());
            }
            internal Rule ClosedAutomatic() => new Rule(Open, Close, true, false);

            internal bool IsOpen(long now) => Mode == "open" ||
                ((Mode == "window" || (Mode == "auto" && _automaticOpen)) &&
                    (!HasOpen || now >= Open) && (!HasClose || now <= Close));
            internal bool IsClosed(long now) => Mode == "closed" ||
                ((Mode == "window" || Mode == "auto") && HasClose && now > Close);
            internal long CloseForDisplay(long now) => Mode == "closed" ? now - 1 : HasClose ? Close : 0;

            private static long ParseJst(string text)
            {
                if (!DateTime.TryParseExact(text, new[] { "yyyy-MM-dd HH:mm:ss", "yyyy/MM/dd HH:mm:ss" },
                    CultureInfo.InvariantCulture, DateTimeStyles.None, out var value))
                    throw new JsonException("Invalid JST exchange window");
                return new DateTimeOffset(DateTime.SpecifyKind(value, DateTimeKind.Unspecified),
                    TimeSpan.FromHours(9)).ToUnixTimeSeconds();
            }
        }

        private readonly Dictionary<string, Rule> _shops;
        private readonly Dictionary<string, Rule> _automaticShops;
        private readonly Dictionary<string, List<Rule>> _items;
        private readonly Dictionary<string, Rule> _releases;
        private readonly Dictionary<string, string[]> _shopItems;
        private readonly string[] _limitedMenu;
        private readonly string[] _regularMenu;
        private readonly string[] _seasonMenu;
        internal readonly long ServerNow;
        internal readonly int ManualCount;

        internal static readonly ExchangeSchedule Empty = new ExchangeSchedule(
            new Dictionary<string, Rule>(StringComparer.Ordinal),
            new Dictionary<string, List<Rule>>(StringComparer.Ordinal),
            new Dictionary<string, Rule>(StringComparer.Ordinal),
            new Dictionary<string, Rule>(StringComparer.Ordinal),
            new Dictionary<string, string[]>(StringComparer.Ordinal),
            Array.Empty<string>(), Array.Empty<string>(), Array.Empty<string>(), 0, 0);

        private ExchangeSchedule(Dictionary<string, Rule> shops, Dictionary<string, List<Rule>> items,
            Dictionary<string, Rule> releases, Dictionary<string, Rule> automaticShops,
            Dictionary<string, string[]> shopItems, string[] limitedMenu, string[] regularMenu,
            string[] seasonMenu, long serverNow, int manualCount)
        {
            _shops = shops; _items = items; _releases = releases;
            _automaticShops = automaticShops;
            _shopItems = shopItems;
            _limitedMenu = limitedMenu; _regularMenu = regularMenu; _seasonMenu = seasonMenu;
            ServerNow = serverNow; ManualCount = manualCount;
        }

        internal static ExchangeSchedule Parse(string json)
        {
            if (json == null || json.Length > 4 * 1024 * 1024)
                throw new JsonException("Exchange schedule payload is unavailable or too large");
            using var document = JsonDocument.Parse(json);
            var root = document.RootElement;
            if (root.ValueKind != JsonValueKind.Object ||
                !root.TryGetProperty("schemaVersion", out var version) || version.GetInt32() != 1 ||
                !root.TryGetProperty("ok", out var ok) || ok.ValueKind != JsonValueKind.True)
                throw new JsonException("Exchange schedule API version mismatch");
            long serverNow = root.GetProperty("nowUnix").GetInt64();
            if (serverNow <= 0) throw new JsonException("Invalid exchange server time");
            var shops = new Dictionary<string, Rule>(StringComparer.Ordinal);
            var automaticShops = new Dictionary<string, Rule>(StringComparer.Ordinal);
            var items = new Dictionary<string, List<Rule>>(StringComparer.Ordinal);
            var releases = new Dictionary<string, Rule>(StringComparer.Ordinal);
            var limitedMenu = new List<string>();
            var regularMenu = new List<string>();
            var seasonMenu = new List<string>();
            var shopItems = new Dictionary<string, string[]>(StringComparer.Ordinal);
            var rows = root.GetProperty("shops");
            if (rows.ValueKind != JsonValueKind.Array || rows.GetArrayLength() > 4096)
                throw new JsonException("Invalid exchange shop array");
            int manualCount = 0;
            foreach (var row in rows.EnumerateArray())
            {
                string label = RequiredLabel(row.GetProperty("label"));
                Rule automatic = Rule.Official(row);
                Rule rule = automatic;
                Rule manual = null;
                if (row.TryGetProperty("override", out var value) && value.ValueKind != JsonValueKind.Null)
                {
                    rule = ReadRule(value);
                    manual = rule;
                    if (row.GetProperty("effectiveOpen").GetBoolean() != rule.IsOpen(serverNow))
                        throw new JsonException("Exchange window disagrees with server verdict");
                    manualCount++;
                }
                if (!shops.TryAdd(label, rule)) throw new JsonException("Duplicate exchange shop label");
                automaticShops.Add(label, automatic);
                if (row.TryGetProperty("limitedLabel", out var alias) && !string.IsNullOrEmpty(alias.GetString()))
                {
                    if (!shops.TryAdd(RequiredLabel(alias), rule))
                        throw new JsonException("Duplicate limited exchange identity");
                    automaticShops.Add(alias.GetString(), automatic);
                    if (manual != null) limitedMenu.Add(alias.GetString());
                }
                if (row.TryGetProperty("kind", out var kind) && kind.GetString() == "regular" &&
                    row.TryGetProperty("uiType", out var type))
                {
                    // A blocker label is a condition to evaluate in the live save,
                    // not proof that an exchange must be omitted from the menu.
                    if (manual != null && type.GetInt64() >= 3) regularMenu.Add(label);
                    if (type.GetInt64() == 3) seasonMenu.Add(label);
                }
                if (!row.TryGetProperty("itemLabels", out var labels) || labels.ValueKind != JsonValueKind.Array)
                    throw new JsonException("Missing exchange item ownership");
                var ownItems = new HashSet<string>(StringComparer.Ordinal);
                foreach (var item in labels.EnumerateArray())
                {
                    string itemLabel = RequiredLabel(item);
                    if (!ownItems.Add(itemLabel)) throw new JsonException("Duplicate exchange item ownership");
                    if (!items.TryGetValue(itemLabel, out var owners))
                        items[itemLabel] = owners = new List<Rule>();
                    owners.Add(manual);
                }
                shopItems.Add(label, ownItems.ToArray());
            }
            var releaseRows = root.GetProperty("releaseOverrides");
            if (releaseRows.ValueKind != JsonValueKind.Array || releaseRows.GetArrayLength() > 16384)
                throw new JsonException("Invalid exchange release array");
            foreach (var row in releaseRows.EnumerateArray())
            {
                string label = RequiredLabel(row.GetProperty("label"));
                if (label == "release.default" || !releases.TryAdd(label, ReadRule(row.GetProperty("override"))))
                    throw new JsonException("Ambiguous exchange release override");
            }
            return new ExchangeSchedule(shops, items, releases, automaticShops,
                shopItems, limitedMenu.ToArray(), regularMenu.ToArray(), seasonMenu.ToArray(), serverNow, manualCount);
        }

        internal ExchangeSchedule WithoutOverrides(bool stale)
        {
            var automatic = _automaticShops;
            if (stale)
            {
                automatic = new Dictionary<string, Rule>(StringComparer.Ordinal);
                foreach (var pair in _automaticShops) automatic[pair.Key] = pair.Value.ClosedAutomatic();
            }
            return new ExchangeSchedule(automatic, new Dictionary<string, List<Rule>>(StringComparer.Ordinal),
                new Dictionary<string, Rule>(StringComparer.Ordinal), automatic,
                _shopItems, Array.Empty<string>(), Array.Empty<string>(), _seasonMenu, ServerNow, 0);
        }

        internal IEnumerable<string> LimitedMenuLabels => _limitedMenu;
        internal IEnumerable<string> RegularMenuLabels => _regularMenu;
        internal IEnumerable<string> SeasonMenuLabels => _seasonMenu;
        internal bool HasCatalogue => _shops.Count > 0;
        internal bool IsSeasonShop(string label) => label != null && Array.IndexOf(_seasonMenu, label) >= 0;
        internal IEnumerable<string> ItemLabelsForShop(string label) =>
            label != null && _shopItems.TryGetValue(label, out var labels) ? labels : Array.Empty<string>();
        // Include effective verdicts so a window boundary, expiry of a snapshot,
        // and restoration to automatic mode invalidate an already-open UI.
        internal string MenuSignature(long now) => string.Join(";", _shops.OrderBy(x => x.Key, StringComparer.Ordinal)
            .Select(x => x.Key + ":" + x.Value.Mode + ":" + x.Value.Open + ":" + x.Value.Close + ":" + x.Value.IsOpen(now)));
        internal string Signature => string.Join(";", _shops.Where(x => x.Value.Mode != "auto")
            .OrderBy(x => x.Key, StringComparer.Ordinal)
            .Select(x => x.Key + ":" + x.Value.Mode + ":" + x.Value.Open + ":" + x.Value.Close));

        private static Rule ReadRule(JsonElement element)
        {
            string mode = element.GetProperty("mode").GetString();
            string open = element.TryGetProperty("openAt", out var value) ? value.GetString() : "";
            string close = element.TryGetProperty("closeAt", out value) ? value.GetString() : "";
            return new Rule(mode, open, close);
        }

        private static string RequiredLabel(JsonElement value)
        {
            string label = value.GetString();
            if (string.IsNullOrEmpty(label) || label.Length > 256 || label.Trim() != label)
                throw new JsonException("Invalid exchange master label");
            return label;
        }

        internal Rule ShopRule(string label) => label != null && _shops.TryGetValue(label, out var rule) ? rule : null;
        internal Rule ReleaseRule(string label) => label != null && _releases.TryGetValue(label, out var rule) ? rule : null;

        internal bool TryShop(string label, long now, out bool open)
        {
            var rule = ShopRule(label);
            open = rule != null && rule.IsOpen(now);
            return rule != null;
        }

        // A shared item remains available while any manually active owner uses
        // it. Only an entirely manually closed owner set can force it closed.
        // NPC/unknown-owner items are excluded by the server catalogue.
        internal bool TryItem(string label, long now, out bool open)
        {
            open = false;
            if (label == null || !_items.TryGetValue(label, out var owners)) return false;
            bool allControlled = owners.Count > 0;
            foreach (var rule in owners)
            {
                if (rule == null) { allControlled = false; continue; }
                if (rule.IsOpen(now)) { open = true; return true; }
            }
            return allControlled;
        }

        internal Rule ActiveItemRule(string label, long now)
        {
            if (label == null || !_items.TryGetValue(label, out var owners)) return null;
            Rule best = null;
            foreach (var rule in owners)
            {
                if (rule == null || !rule.IsOpen(now)) continue;
                if (!rule.HasClose) return rule;
                if (best == null || rule.Close > best.Close) best = rule;
            }
            return best;
        }
    }
}
