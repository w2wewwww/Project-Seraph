using System;
using System.Collections.Generic;
using System.Linq;

namespace Seraph.ShopFix
{
    // The adapters supply real native objects. This policy only changes menu
    // membership and time filtering; it never creates or resets purchase data.
    internal static class ExchangeView
    {
        internal static bool CanRefresh(bool activeView, int listFrame, bool tutorialRunning) =>
            activeView && listFrame == 0 && !tutorialRunning;

        internal static bool TutorialBlocksRefresh(bool scriptPresent, bool scriptFinalized) =>
            scriptPresent && !scriptFinalized;

        internal static (int Category, int Tab) SelectCategory<T>(T[][] groups, string requested,
            Func<T, string, bool> contains)
        {
            if (!string.IsNullOrEmpty(requested))
                for (int i = 0; i < groups.Length; i++)
                    for (int j = 0; j < groups[i].Length; j++)
                        if (contains(groups[i][j], requested)) return (i, j);
            return (0, 0);
        }

        internal static bool TryBuildItems<T>(ExchangeSchedule schedule, string shopLabel, long now,
            bool blocked, IEnumerable<T> rawItems, Func<T, string> label, Func<T, bool> visible,
            Func<T, int> priority, Func<T, long> id, out T[] items) where T : class
        {
            items = null;
            var rule = schedule.ShopRule(shopLabel);
            if (rule == null || rule.Mode == "auto") return false;
            if (!rule.IsOpen(now) || blocked)
            {
                items = Array.Empty<T>();
                return true;
            }
            var owned = schedule.ItemLabelsForShop(shopLabel).ToHashSet(StringComparer.Ordinal);
            var seen = new HashSet<string>(StringComparer.Ordinal);
            items = rawItems.Where(item => item != null && owned.Contains(label(item)) &&
                    seen.Add(label(item)) && visible(item))
                .OrderByDescending(priority).ThenBy(id).ToArray();
            return true;
        }

        internal static T[][] ReplaceSeasonGroups<T>(IEnumerable<T[]> nativeGroups, IEnumerable<T> openSeasons,
            Func<T, bool> isManagedSeason, Func<T, int> priority)
        {
            // The shipped season UI has exactly two tabs. A separate category
            // per season supports any number of independently scheduled shops.
            var groups = nativeGroups.Select(group => group.Where(x => !isManagedSeason(x)).ToArray())
                .Where(group => group.Length > 0).ToList();
            groups.AddRange(openSeasons.Select(season => new[] { season }));
            return groups.OrderBy(group => priority(group[0])).ToArray();
        }
    }
}
