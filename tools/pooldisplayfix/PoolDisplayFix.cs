using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Net.Http;
using System.Reflection;
using System.Text;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Threading;
using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using HarmonyLib;

namespace Seraph.PoolDisplayFix
{
    // 客户端抽卡页“本地时间窗”闸门放行插件 v1.4（私服专用，官服零注入）。
    //
    // 背景：app/start 的 lotteryShop 只是一串 ID（服务器 poolsched/poolwindow 决定成员），
    // 但客户端渲染时还会用自带打包的 MasterRelease 窗口对每个池二次过滤（T2），
    // 官方已结束的池即使被服务器下发也会被本地闸门拦掉；列表构建器（native）在
    // IsOpened 之后还有一道不走任何 getter 的内联过滤，所以在 GetActiveShopList
    // 返回结果上直接补池对象（v1.2 起）。
    //
    // v1.3：只放行 lilypad 管理端点（GET /api/admin/lottery-shops）里
    // override 非空——即面板上手动调整过时间窗/强制开关——的池；
    // customWindow 的行用面板 openAt/closeAt 作客户端窗口值（倒计时与面板一致）。
    //
    // v1.4：注入前置条件 = 游戏目录 clientpatch\clientpatch.toml 是私服 profile
    // （lilypad api_base 指向本地服务器）。官服模式下：不打补丁、不起轮询；
    // 运行中切到官服（重放/替换 clientpatch.toml 后）15 秒内自动卸载全部补丁并清空作用域。
    [BepInPlugin("seraph.pooldisplayfix", "PoolDisplayFix", "1.4.0")]
    public class PoolDisplayFixPlugin : BasePlugin
    {
        internal static new ManualLogSource Log;
        const BindingFlags BF = BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic;
        const string HarmonyId = "seraph.pooldisplayfix";

        private static PropertyInfo _piActiveRepo;
        private static MethodInfo _miIsActive;
        private static readonly HashSet<string> _logged = new HashSet<string>();

        // ---- 私服模式判定 ----
        private static string _marker = "127.0.0.1";
        private static bool _installed;
        private static Harmony _hm;

        // ---- 作用域 ----
        private struct ScopeInfo { public long Open; public long Close; public bool HasWindow; }
        private static volatile Dictionary<long, ScopeInfo> _scope = new Dictionary<long, ScopeInfo>();
        private static bool _unblockAll;
        private static HttpClient _http;
        private static Timer _timer;
        private static string _url = "";
        private static string _lastScopeSig = "";

        // releaseLabel 集合缓存（作用域内池的标签，10 秒 TTL）
        private static HashSet<string> _servedLabels;
        private static DateTime _servedLabelsAt = DateTime.MinValue;
        private static bool _building;

        private const string JsonTimeFormat = "yyyy-MM-dd HH:mm:ss";

        public override void Load()
        {
            Log = base.Log;
            Log.LogInfo("[PoolDisplayFix] plugin v1.4 loaded");

            _url = Config.Bind("General", "AdminUrl",
                "http://127.0.0.1:8443/api/admin/lottery-shops",
                "lilypad admin endpoint providing override/window records").Value;
            var token = Config.Bind("General", "AdminToken", "",
                "X-Admin-Token value from server config").Value;
            var refresh = Math.Max(5, Config.Bind("General", "RefreshSeconds", 15,
                "scope/mode refresh interval in seconds").Value);
            _marker = Config.Bind("General", "PrivateApiMarker", "127.0.0.1",
                "clientpatch.toml 中表明私服 profile 的 api_base 子串；留空=不做官服保护").Value;
            _unblockAll = Config.Bind("General", "UnblockAllDistributed", false,
                "调试开关：true=放行所有服务器下发的池（v1.2 行为）").Value;

            _hm = new Harmony(HarmonyId);
            if (!string.IsNullOrEmpty(token))
            {
                _http = new HttpClient { Timeout = TimeSpan.FromSeconds(5) };
                _http.DefaultRequestHeaders.Add("X-Admin-Token", token);
            }
            else
            {
                Log.LogWarning("[PoolDisplayFix] AdminToken 未配置：作用域为空，插件不会放行任何池");
            }

            if (PrivateMode())
                Enable();
            else
                Log.LogWarning("[PoolDisplayFix] 未检测到私服 clientpatch 标志 → 官服模式，本次不注入任何补丁（仅保留模式轮询）");

            _timer = new Timer(_ => { try { ModeTick(); } catch (Exception e) { Log.LogWarning("[PoolDisplayFix] tick: " + e.Message); } },
                null, TimeSpan.FromSeconds(refresh), TimeSpan.FromSeconds(refresh));
        }

        // clientpatch.toml 的 lilypad api_base 指向本地私服才算私服模式
        private static bool PrivateMode()
        {
            try
            {
                if (string.IsNullOrEmpty(_marker)) return true; // 显式关闭保护
                var f = Path.Combine(Paths.GameRootPath, "clientpatch", "clientpatch.toml");
                if (!File.Exists(f)) return false;
                var txt = File.ReadAllText(f);
                return Regex.IsMatch(txt, "api_base\\s*=\\s*\"[^\"]*" + Regex.Escape(_marker));
            }
            catch { return false; }
        }

        private void ModeTick()
        {
            bool priv = PrivateMode();
            if (priv && !_installed)
            {
                Log.LogInfo("[PoolDisplayFix] 检测到切回私服，恢复注入");
                Enable();
            }
            else if (!priv && _installed)
            {
                Disable();
                Log.LogWarning("[PoolDisplayFix] 检测到切换到官服 profile：已卸载全部补丁并清空放行集合");
            }
            if (priv && _http != null)
                FetchScope();
        }

        private void Enable()
        {
            _installed = true;
            InstallPatches();
            if (_http != null) FetchScope();
        }

        private void Disable()
        {
            try { _hm?.UnpatchSelf(); } catch { }
            _scope = new Dictionary<long, ScopeInfo>();
            _servedLabels = null;
            _lastScopeSig = "";
            _installed = false;
        }

        private void InstallPatches()
        {
            var shop = AccessTools.TypeByName("Lily.DomainLotteryShop");
            if (shop == null)
            {
                Log.LogWarning("[PoolDisplayFix] Lily.DomainLotteryShop 未找到，未打任何补丁");
                return;
            }
            if (_piShopId == null)
                _piShopId = shop.GetProperty("id", BF);

            Safe(AccessTools.Method(shop, "IsOpened"), nameof(OpenedPostfix), "IsOpened");
            Safe(AccessTools.Method(shop, "IsExpired"), nameof(ExpiredPostfix), "IsExpired");
            Safe(AccessTools.Method(shop, "get_isDisplayed"), nameof(DisplayedPostfix), "isDisplayed");
            Safe(AccessTools.Method(shop, "GetOpenAt"), nameof(OpenAtPostfix), "GetOpenAt");
            Safe(AccessTools.Method(shop, "GetCloseAt"), nameof(CloseAtPostfix), "GetCloseAt");

            var lua = AccessTools.TypeByName("LuaMethod");
            if (lua != null)
                Safe(AccessTools.Method(lua, "IsOpened"), nameof(LuaOpenedPostfix), "LuaMethod.IsOpened");

            var repo = AccessTools.TypeByName("Lily.DomainLotteryShopRepository");
            if (repo != null)
            {
                foreach (var m in AccessTools.GetDeclaredMethods(repo))
                {
                    if (m.Name != "GetActiveShopList") continue;
                    var pr = m.GetParameters();
                    if (pr.Length == 0) Safe(m, nameof(ListPostfix0), "GetActiveShopList()");
                    else if (pr.Length == 1) Safe(m, nameof(ListPostfix1), "GetActiveShopList(bool)");
                }
            }
            Log.LogInfo("[PoolDisplayFix] 补丁完成（私服模式）");
        }

        private static PropertyInfo _piShopId;

        private void Safe(MethodInfo target, string postfixName, string tag)
        {
            if (target == null) { Log.LogWarning($"[PoolDisplayFix] 未找到目标方法: {tag}"); return; }
            try
            {
                var mi = typeof(PoolDisplayFixPlugin).GetMethod(postfixName,
                    BindingFlags.NonPublic | BindingFlags.Static);
                _hm.Patch(target, postfix: new HarmonyMethod(mi));
                Log.LogInfo($"[PoolDisplayFix] 已挂钩 {tag}");
            }
            catch (Exception e)
            {
                Log.LogWarning($"[PoolDisplayFix] patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        // ---- 作用域拉取 ----
        private void FetchScope()
        {
            try
            {
                var json = _http.GetStringAsync(_url).GetAwaiter().GetResult();
                var next = new Dictionary<long, ScopeInfo>();
                using var doc = JsonDocument.Parse(json);
                if (doc.RootElement.TryGetProperty("shops", out var shops))
                {
                    foreach (var el in shops.EnumerateArray())
                    {
                        try
                        {
                            if (!el.TryGetProperty("override", out var ov)) continue;
                            if (ov.ValueKind != JsonValueKind.String || string.IsNullOrEmpty(ov.GetString())) continue;
                            long id = el.GetProperty("id").GetInt64();
                            var info = new ScopeInfo();
                            bool custom = el.TryGetProperty("customWindow", out var cw) && cw.ValueKind == JsonValueKind.True;
                            if (custom)
                            {
                                var open = ParseTime(el, "openAt");
                                var close = ParseTime(el, "closeAt");
                                if (open.HasValue && close.HasValue && close.Value > open.Value)
                                {
                                    info.Open = open.Value; info.Close = close.Value; info.HasWindow = true;
                                }
                            }
                            next[id] = info;
                        }
                        catch { }
                    }
                }
                ApplyScope(next);
            }
            catch (Exception e)
            {
                if (_scope.Count > 0)
                    Log.LogWarning("[PoolDisplayFix] 作用域拉取失败，已清空放行集合: " + e.Message);
                ApplyScope(new Dictionary<long, ScopeInfo>());
            }
        }

        private void ApplyScope(Dictionary<long, ScopeInfo> next)
        {
            _scope = next;
            _servedLabels = null;
            var sb = new StringBuilder();
            foreach (var kv in next) sb.Append(kv.Key).Append(',');
            var sig = sb.ToString();
            if (sig != _lastScopeSig)
            {
                _lastScopeSig = sig;
                Log.LogInfo($"[PoolDisplayFix] 作用域已更新({next.Count})：[{sig.TrimEnd(',')}]");
            }
        }

        // 面板时间按 UTC 解析——与客户端对 master 字符串的既成语义一致
        private static long? ParseTime(JsonElement el, string prop)
        {
            try
            {
                if (!el.TryGetProperty(prop, out var v)) return null;
                if (v.ValueKind != JsonValueKind.String) return null;
                var s = v.GetString();
                if (string.IsNullOrEmpty(s)) return null;
                var dt = DateTime.ParseExact(s, JsonTimeFormat, CultureInfo.InvariantCulture,
                    DateTimeStyles.AssumeUniversal | DateTimeStyles.AdjustToUniversal);
                return new DateTimeOffset(dt, TimeSpan.Zero).ToUnixTimeSeconds();
            }
            catch { return null; }
        }

        // 放行条件：私服模式已注入 且（作用域内 或 调试全体模式）且服务器正在下发该池
        private static bool Unblock(long id)
        {
            if (id == 0) return false;
            if (!_installed) return false;
            if (!_unblockAll && !_scope.ContainsKey(id)) return false;
            return Served(id);
        }

        private static IEnumerable<long> Candidates()
        {
            if (!_unblockAll) return _scope.Keys;
            return FindAllIds(ActiveRepo());
        }

        private static List<long> FindAllIds(object actRepo)
        {
            var ids = new List<long>();
            try
            {
                if (actRepo == null) return ids;
                var findAll = actRepo.GetType().GetMethod("FindAll",
                    BindingFlags.Public | BindingFlags.Instance, null, Type.EmptyTypes, null);
                var raw = findAll?.Invoke(actRepo, null);
                if (raw == null) return ids;
                int count = (int)raw.GetType().GetProperty("Count").GetValue(raw);
                var getItem = raw.GetType().GetMethod("get_Item");
                for (int i = 0; i < count; i++)
                {
                    try { ids.Add((long)getItem.Invoke(raw, new object[] { i })); } catch { }
                }
            }
            catch { }
            return ids;
        }

        private static bool Served(long id)
        {
            try
            {
                var repo = ActiveRepo();
                if (repo == null) return false;
                if (_miIsActive == null)
                {
                    _miIsActive = repo.GetType().GetMethod("IsActive",
                        BindingFlags.Public | BindingFlags.Instance, null, new[] { typeof(long) }, null);
                    if (_miIsActive == null) return false;
                }
                return (bool)_miIsActive.Invoke(repo, new object[] { id });
            }
            catch { return false; }
        }

        private static long IdOf(object instance)
        {
            try
            {
                if (_piShopId == null || instance == null) return 0;
                return (long)_piShopId.GetValue(instance);
            }
            catch { return 0; }
        }

        private static void Note(string what, string detail)
        {
            var key = what + ":" + detail;
            lock (_logged)
            {
                if (!_logged.Add(key)) return;
            }
            Log.LogInfo($"[PoolDisplayFix] {what} 放行 {detail}");
        }

        private static long NowUnix() => DateTimeOffset.UtcNow.ToUnixTimeSeconds();

        private static bool ScopeWindow(long id, out long openAt, out long closeAt)
        {
            openAt = 0; closeAt = 0;
            if (!_scope.TryGetValue(id, out var info)) return false;
            if (info.HasWindow) { openAt = info.Open; closeAt = info.Close; }
            else { openAt = 0; closeAt = NowUnix() + 30L * 86400; }
            return true;
        }

        private static void OpenedPostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = IdOf(__instance);
            if (Unblock(id)) { __result = true; Note("IsOpened", "id=" + id); }
        }

        private static void ExpiredPostfix(object __instance, ref bool __result)
        {
            if (!__result) return;
            var id = IdOf(__instance);
            if (Unblock(id)) { __result = false; Note("IsExpired", "id=" + id); }
        }

        private static void DisplayedPostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = IdOf(__instance);
            if (Unblock(id)) { __result = true; Note("isDisplayed", "id=" + id); }
        }

        private static void OpenAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = IdOf(__instance);
                if (id == 0 || !Unblock(id)) return;
                if (!ScopeWindow(id, out var open, out _)) return;
                if (__result > open) { __result = open; Note("GetOpenAt", "id=" + id); }
            }
            catch { }
        }

        private static void CloseAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = IdOf(__instance);
                if (id == 0 || !Unblock(id)) return;
                if (!ScopeWindow(id, out _, out var close)) return;
                if (__result < close) { __result = close; Note("GetCloseAt", "id=" + id); }
            }
            catch { }
        }

        private static void LuaOpenedPostfix(string releaseLabel, ref bool __result)
        {
            if (__result || string.IsNullOrEmpty(releaseLabel)) return;
            try
            {
                if (ServedLabels().Contains(releaseLabel))
                {
                    __result = true;
                    Note("Lua.IsOpened", "label=" + releaseLabel);
                }
            }
            catch { }
        }

        // ---- GetActiveShopList 结果补入（仅作用域内的池） ----
        private static void ListPostfix0(object __result) { PatchList(__result); }
        private static void ListPostfix1(object __result) { PatchList(__result); }

        private static void PatchList(object list)
        {
            if (list == null) return;
            if (!_installed) return;
            if (_scope.Count == 0 && !_unblockAll) return;
            try
            {
                var lt = list.GetType();
                var countProp = lt.GetProperty("Count");
                var getItem = lt.GetMethod("get_Item");
                var add = lt.GetMethod("Add", new[] { getItem.ReturnType });
                if (countProp == null || getItem == null || add == null) return;

                var existing = new HashSet<long>();
                int n = (int)countProp.GetValue(list);
                for (int i = 0; i < n; i++)
                {
                    var id = IdOf(getItem.Invoke(list, new object[] { i }));
                    if (id != 0) existing.Add(id);
                }

                var shopRepo = ShopRepo();
                if (shopRepo == null) return;
                var getOrNull = shopRepo.GetType().GetMethod("GetOrNull",
                    BindingFlags.Public | BindingFlags.Instance, null, new[] { typeof(long) }, null);
                if (getOrNull == null) return;

                foreach (var id in Candidates())
                {
                    if (existing.Contains(id)) continue;
                    if (!Served(id)) continue;
                    var shopObj = getOrNull.Invoke(shopRepo, new object[] { id });
                    if (shopObj == null) continue;
                    try { add.Invoke(list, new[] { shopObj }); } catch { continue; }
                    existing.Add(id);
                    Note("补入列表", "id=" + id);
                }
            }
            catch { }
        }

        private static object ActiveRepo()
        {
            try
            {
                if (_piActiveRepo == null)
                {
                    var domainT = AccessTools.TypeByName("Lily.Domain");
                    if (domainT == null) return null;
                    _piActiveRepo = domainT.GetProperty("activeLotteryShop",
                        BindingFlags.Public | BindingFlags.Static);
                }
                return _piActiveRepo?.GetValue(null);
            }
            catch { return null; }
        }

        private static object ShopRepo()
        {
            try
            {
                var domainT = AccessTools.TypeByName("Lily.Domain");
                return domainT?.GetProperty("lotteryShop",
                    BindingFlags.Public | BindingFlags.Static)?.GetValue(null);
            }
            catch { return null; }
        }

        // 作用域内池的 releaseLabel 集合（供 Lua 全局闸门比对）
        private static HashSet<string> ServedLabels()
        {
            var now = DateTime.UtcNow;
            if (_servedLabels != null && (now - _servedLabelsAt).TotalSeconds < 10)
                return _servedLabels;
            if (_building) return _servedLabels ?? new HashSet<string>();

            var set = new HashSet<string>();
            _building = true;
            try
            {
                var shopRepo = ShopRepo();
                if (shopRepo != null)
                {
                    var getOrNull = shopRepo.GetType().GetMethod("GetOrNull",
                        BindingFlags.Public | BindingFlags.Instance, null, new[] { typeof(long) }, null);
                    if (getOrNull != null)
                    {
                        foreach (var id in Candidates())
                        {
                            try
                            {
                                if (!Served(id)) continue;
                                var shopObj = getOrNull.Invoke(shopRepo, new object[] { id });
                                if (shopObj == null) continue;
                                var master = shopObj.GetType().GetProperty("master", BF)?.GetValue(shopObj);
                                var lbl = master?.GetType().GetProperty("ReleaseLabel", BF)?.GetValue(master) as string;
                                if (!string.IsNullOrEmpty(lbl)) set.Add(lbl);
                            }
                            catch { }
                        }
                    }
                }
            }
            catch { }
            finally
            {
                _servedLabels = set;
                _servedLabelsAt = set.Count == 0 ? DateTime.MinValue : now;
                _building = false;
            }
            return set;
        }
    }
}
