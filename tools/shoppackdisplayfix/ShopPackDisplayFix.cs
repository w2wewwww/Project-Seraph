using System;
using System.Collections.Generic;
using System.IO;
using System.Net.Http;
using System.Reflection;
using System.Text.RegularExpressions;
using System.Threading;
using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using HarmonyLib;

namespace Seraph.ShopPackDisplayFix
{
    // 客户端商店礼包“本地时间窗”闸门放行插件 v1.2（私服专用，官服零注入）。
    //
    // v1.2：显示逻辑忠于官服——非 startdash 的 pack 完全由客户端自带的
    // MasterRelease 闸门决定（服务器只按同一份 master 决定下发与否，不再
    // 强行放行/改窗口）；插件只补静态 master 快照表达不了的例外：
    // startdash 系（7日間限定）的官服窗口是“建号起 7 天”，快照里的窗口
    // 是写死的过期值，因此仅对 startdash 系放行，窗口值用服务端
    // /api/admin/shop-packs 下发的 startdashOpenAt/CloseAt（建号→+7d）。
    //
    // 私服模式判定与 PoolDisplayFix v1.4 相同：clientpatch.toml 的 lilypad
    // api_base 指向本地服务器才注入；官服模式不打补丁，运行中切换 15 秒内自动卸载。
    [BepInPlugin("seraph.shoppackdisplayfix", "ShopPackDisplayFix", "1.12.0")]
    public class ShopPackDisplayFixPlugin : BasePlugin
    {
        internal static new ManualLogSource Log;
        const BindingFlags BF = BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic;
        const string HarmonyId = "seraph.shoppackdisplayfix";

        private static readonly HashSet<string> _logged = new HashSet<string>();

        // ---- 私服模式判定 ----
        private static string _marker = "127.0.0.1";
        private static bool _installed;
        private static Harmony _hm;

        // ---- 作用域 ----
        private static volatile HashSet<long> _scope = new HashSet<long>();
        private static long _sdOpen;   // startdash 窗口（建号）
        private static long _sdClose;  // startdash 窗口（建号+7d）
        private static HttpClient _http;
        private static Timer _timer;
        private static string _url = "";
        private static string _lastScopeSig = "";

        // ---- 反射缓存 ----
        private static PropertyInfo _piMasterId;
        private static PropertyInfo _piMasterType;
        private static PropertyInfo _piMasterLabel;
        private static PropertyInfo _piMaster;
        private static MethodInfo _miRepoValidTerm;

        public override void Load()
        {
            Log = base.Log;
            Log.LogInfo("[ShopPackDisplayFix] plugin v1.12 loaded");

            _url = Config.Bind("General", "AdminUrl",
                "http://127.0.0.1:8443/api/admin/shop-packs",
                "lilypad admin endpoint providing the active pack scope").Value;
            var token = Config.Bind("General", "AdminToken", "",
                "X-Admin-Token value from server config").Value;
            var refresh = Math.Max(5, Config.Bind("General", "RefreshSeconds", 15,
                "scope/mode refresh interval in seconds").Value);
            _marker = Config.Bind("General", "PrivateApiMarker", "127.0.0.1",
                "clientpatch.toml 中表明私服 profile 的 api_base 子串；留空=不做官服保护").Value;

            _hm = new Harmony(HarmonyId);
            if (!string.IsNullOrEmpty(token))
            {
                _http = new HttpClient { Timeout = TimeSpan.FromSeconds(5) };
                _http.DefaultRequestHeaders.Add("X-Admin-Token", token);
            }
            else
            {
                Log.LogWarning("[ShopPackDisplayFix] AdminToken 未配置：作用域为空，插件不会放行任何 pack");
            }

            if (PrivateMode())
                Enable();
            else
                Log.LogWarning("[ShopPackDisplayFix] 未检测到私服 clientpatch 标志 → 官服模式，本次不注入任何补丁（仅保留模式轮询）");

            _timer = new Timer(_ => { try { ModeTick(); } catch (Exception e) { Log.LogWarning("[ShopPackDisplayFix] tick: " + e.Message); } },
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
                Log.LogInfo("[ShopPackDisplayFix] 检测到切回私服，恢复注入");
                Enable();
            }
            else if (!priv && _installed)
            {
                Disable();
                Log.LogWarning("[ShopPackDisplayFix] 检测到切换到官服 profile：已卸载全部补丁并清空作用域");
            }
            if (priv && _http != null)
                FetchScope();
        }

        // 主线程探针（CreatePackProductEntities postfix，商店打开时触发一次）：
        // 直读仓储 productList，确认服务器下发的商品是否到达域仓储层。
        // il2cpp interop 调用必须在 Unity 主线程——绝不放定时器线程。
        private static bool _diagDone;

        private static void ShopProbePostfix(object __instance, object[] __args, ref object __result)
        {
            if (_diagDone || !_installed) return;
            try
            {
                var repo = GamelibRepo();
                if (repo == null) { Note("RepoIds", "repo null"); return; }
                var plist = repo.GetType().GetProperty("productList", BF)?.GetValue(repo);
                if (plist == null) { Note("RepoIds", "plist null"); return; }

                var ptype = plist.GetType();
                var gArgs = ptype.GetGenericArguments();
                var elemName = gArgs != null && gArgs.Length > 0 ? gArgs[0].FullName : "none";
                var countProp = ptype.GetProperty("Count");
                var getItem = ptype.GetMethod("get_Item");
                if (countProp == null || getItem == null)
                { Note("RepoIds", "elemType=" + elemName + " members missing"); _diagDone = true; return; }

                int n = (int)countProp.GetValue(plist);
                bool isProduct = elemName != null && elemName.Contains("GreeGameLib.Product");
                bool isDomain = elemName != null && elemName.Contains("DomainGamelibProduct");
                MethodInfo getMaster = null;
                if (isProduct)
                    getMaster = repo.GetType().GetMethod("GetMaster",
                        BindingFlags.Public | BindingFlags.Static, null, new[] { gArgs[0] }, null);
                Note("RepoIds", "elemType=" + elemName + " n=" + n + " mode=" + (isProduct ? "GetMaster" : isDomain ? "domain-master" : "type-unknown"));

                var sb = new System.Text.StringBuilder();
                for (int i = 0; i < n; i++)
                {
                    try
                    {
                        var item = getItem.Invoke(plist, new object[] { i });
                        if (item == null) { sb.Append("null,"); continue; }
                        if (isProduct && getMaster != null)
                        {
                            var master = getMaster.Invoke(null, new[] { item });
                            if (_piMasterId == null && master != null)
                                _piMasterId = master.GetType().GetProperty("Id", BF);
                            sb.Append(Convert.ToInt64(_piMasterId?.GetValue(master) ?? 0L)).Append(',');
                        }
                        else if (isDomain)
                        {
                            var master = item.GetType().GetProperty("master", BF)?.GetValue(item);
                            if (_piMasterId == null && master != null)
                                _piMasterId = master.GetType().GetProperty("Id", BF);
                            sb.Append(Convert.ToInt64(_piMasterId?.GetValue(master) ?? 0L)).Append(',');
                        }
                        else
                        {
                            sb.Append(item.GetType().Name).Append(','); // 类型未知，只报代理类型
                        }
                    }
                    catch { sb.Append("?,"); }
                }
                Note("RepoIds", "[" + sb.ToString().TrimEnd(',') + "]");
                _diagDone = true;
            }
            catch (Exception e)
            {
                Note("RepoIdsErr", e.GetType().Name + ": " + e.Message);
                _diagDone = true;
            }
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
            ApplyScope(new HashSet<long>());
            _installed = false;
        }

        private void InstallPatches()
        {
            var prod = AccessTools.TypeByName("Lily.DomainGamelibProduct");
            if (prod == null)
            {
                Log.LogWarning("[ShopPackDisplayFix] Lily.DomainGamelibProduct 未找到，未打任何补丁");
                return;
            }

            Safe(AccessTools.Method(prod, "IsValidTerm"), nameof(ValidTermPostfix), "IsValidTerm");
            Safe(AccessTools.Method(prod, "IsPurchasable"), nameof(PurchasablePostfix), "IsPurchasable");
            Safe(AccessTools.Method(prod, "GetOpenAt"), nameof(OpenAtPostfix), "GetOpenAt");
            Safe(AccessTools.Method(prod, "GetCloseAt"), nameof(CloseAtPostfix), "GetCloseAt");

            var repo = AccessTools.TypeByName("Lily.DomainGamelibProductRepository");
            if (repo != null)
            {
                var vt = AccessTools.Method(repo, "IsValidTerm");
                if (vt != null && vt.GetParameters().Length == 1)
                {
                    _miRepoValidTerm = vt;
                    Safe(vt, nameof(RepoValidTermPostfix), "Repository.IsValidTerm(Product)");
                }
                else if (vt == null)
                {
                    Log.LogWarning("[ShopPackDisplayFix] 未找到目标方法: Repository.IsValidTerm");
                }
                // 诊断钩子（Update/RegisterCache）在 il2cpp 泛型参数上 Harmony
                // IL 编译失败，v1.4 起移除；重建 postfix 自带 products/orig/kept 日志。
            }

            // 诊断结论（v1.8~v1.10）：CreatePackProductEntities 内部无时间闸门
            // （反汇编证实），332/333 在到达 UI 前已被上游丢弃；实体重建绕过原
            // 构建配套状态导致空白位，v1.9 起移除重建。v1.10 的定时器线程探针
            // 崩溃教训：il2cpp interop 调用必须在 Unity 主线程——v1.11 把探针
            // 挂进主线程钩子（商店打开时的 CreatePackProductEntities postfix）。
            var sub = AccessTools.TypeByName("Lily.UIHcShopWithSubscriptionPresenter");
            if (sub != null)
                Safe(AccessTools.Method(sub, "CreatePackProductEntities"), nameof(ShopProbePostfix), "WithSubscription.CreatePackProductEntities(探针)");
            else
                Log.LogWarning("[ShopPackDisplayFix] 未找到目标类型: Lily.UIHcShopWithSubscriptionPresenter");

            Log.LogInfo("[ShopPackDisplayFix] 补丁完成（私服模式）");
        }

        private void Safe(MethodInfo target, string postfixName, string tag)
        {
            if (target == null) { Log.LogWarning("[ShopPackDisplayFix] 未找到目标方法: " + tag); return; }
            try
            {
                var mi = typeof(ShopPackDisplayFixPlugin).GetMethod(postfixName,
                    BindingFlags.NonPublic | BindingFlags.Static);
                _hm.Patch(target, postfix: new HarmonyMethod(mi));
                Log.LogInfo("[ShopPackDisplayFix] 已挂钩 " + tag);
            }
            catch (Exception e)
            {
                Log.LogWarning($"[ShopPackDisplayFix] patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        // ---- 作用域拉取 ----
        private void FetchScope()
        {
            try
            {
                var json = _http.GetStringAsync(_url).GetAwaiter().GetResult();
                var next = new HashSet<long>();
                long sdOpen = 0, sdClose = 0;
                using var doc = System.Text.Json.JsonDocument.Parse(json);
                var root = doc.RootElement;
                if (root.TryGetProperty("startdashOpenAt", out var so)) sdOpen = so.GetInt64();
                if (root.TryGetProperty("startdashCloseAt", out var sc)) sdClose = sc.GetInt64();
                if (root.TryGetProperty("active", out var arr) &&
                    arr.ValueKind == System.Text.Json.JsonValueKind.Array)
                {
                    foreach (var el in arr.EnumerateArray())
                    {
                        if (long.TryParse(el.GetString(), out var id) && id != 0) next.Add(id);
                    }
                }
                _sdOpen = sdOpen;
                _sdClose = sdClose;
                ApplyScope(next);
            }
            catch (Exception e)
            {
                if (_scope.Count > 0)
                    Log.LogWarning("[ShopPackDisplayFix] 作用域拉取失败，已清空放行集合: " + e.Message);
                ApplyScope(new HashSet<long>());
            }
        }

        private void ApplyScope(HashSet<long> next)
        {
            _scope = next;
            var sb = new System.Text.StringBuilder();
            foreach (var id in next) sb.Append(id).Append(',');
            var sig = sb.ToString();
            if (sig != _lastScopeSig)
            {
                _lastScopeSig = sig;
                Log.LogInfo("[ShopPackDisplayFix] 作用域已更新(" + next.Count + ")：[" + sig.TrimEnd(',') + "]");
            }
        }

        // ---- 白名单判定 ----

        // 从 DomainGamelibProduct 实例取 master id/type/label
        private static long MasterId(object instance, out int type, out string label)
        {
            type = -1; label = null;
            try
            {
                if (instance == null) return 0;
                if (_piMaster == null)
                {
                    _piMaster = instance.GetType().GetProperty("master", BF);
                }
                var master = _piMaster?.GetValue(instance);
                if (master == null) return 0;
                if (_piMasterId == null)
                {
                    _piMasterId = master.GetType().GetProperty("Id", BF);
                    _piMasterType = master.GetType().GetProperty("Type", BF);
                    _piMasterLabel = master.GetType().GetProperty("Label", BF);
                }
                type = Convert.ToInt32(_piMasterType?.GetValue(master) ?? -1);
                label = _piMasterLabel?.GetValue(master) as string;
                return Convert.ToInt64(_piMasterId?.GetValue(master) ?? 0L);
            }
            catch { return 0; }
        }

        // 作用域内 type=Pack 的商品一律放行（服务器 /api/admin/shop-packs 已按
        // 官服 MasterRelease 窗口筛过；本地 master 快照的窗口是过期的静态值，
        // 注册期 IsValidTerm(Product) 会用快照误拦）。startdash 系额外享受
        // 建号→+7 天的真实窗口（快照完全表达不了该窗口）。
        private static bool Allow(long id, int type, string label)
        {
            return _installed && type == 1 && id != 0 && _scope.Contains(id);
        }

        private static bool IsStartDash(string label)
        {
            return !string.IsNullOrEmpty(label)
                && label.IndexOf("startdash", StringComparison.OrdinalIgnoreCase) >= 0;
        }

        private static void Note(string what, string detail)
        {
            var key = what + ":" + detail;
            lock (_logged)
            {
                if (!_logged.Add(key)) return;
            }
            Log.LogInfo("[ShopPackDisplayFix] " + what + " 放行 " + detail);
        }

        private static long NowUnix() => DateTimeOffset.UtcNow.ToUnixTimeSeconds();

        // ---- Postfix ----

        private static void ValidTermPostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = MasterId(__instance, out var type, out var label);
            if (Allow(id, type, label)) { __result = true; Note("IsValidTerm", "id=" + id); }
        }

        private static void PurchasablePostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = MasterId(__instance, out var type, out var label);
            if (Allow(id, type, label)) { __result = true; Note("IsPurchasable", "id=" + id); }
        }

        private static void OpenAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = MasterId(__instance, out var type, out var label);
                if (!Allow(id, type, label) || __result <= 0) return;
                var open = IsStartDash(label) ? _sdOpen : 0;
                if (open != 0 && __result > open) { __result = open; Note("GetOpenAt", "id=" + id); }
            }
            catch { }
        }

        private static void CloseAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = MasterId(__instance, out var type, out var label);
                if (!Allow(id, type, label)) return;
                var close = IsStartDash(label) ? _sdClose : NowUnix() + 30L * 86400;
                if (close > 0 && __result < close) { __result = close; Note("GetCloseAt", "id=" + id); }
            }
            catch { }
        }

        // Repository.IsValidTerm(Product)：借 GetOrNull(Product) 还原域对象再判定
        private static void RepoValidTermPostfix(object __instance, object product, ref bool __result)
        {
            if (__result || !_installed) return;
            try
            {
                if (product == null) return;
                var getOrNull = __instance.GetType().GetMethod("GetOrNull",
                    BF, null, new[] { product.GetType() }, null);
                var dom = getOrNull?.Invoke(__instance, new[] { product });
                if (dom == null) return;
                var id = MasterId(dom, out var type, out var label);
                if (Allow(id, type, label)) { __result = true; Note("Repo.IsValidTerm", "id=" + id); }
            }
            catch { }
        }

        // ---- 实体数组重建 ----

        // 宽松方法查找：按名匹配、参数数量=1，参数类型全名相等或参数类型名相等
        private static MethodInfo FindMethod(Type type, string name, Type paramType)
        {
            foreach (var m in type.GetMethods(BF))
            {
                if (m.Name != name) continue;
                var ps = m.GetParameters();
                if (ps.Length != 1) continue;
                if (paramType == null) return m;
                if (ps[0].ParameterType == paramType) return m;
                if (ps[0].ParameterType.FullName == paramType.FullName) return m;
                if (ps[0].ParameterType.Name == paramType.Name) return m;
            }
            return null;
        }

        // 沿基类链逐级 DeclaredOnly 查找（Type.GetMethods 不返回基类的私有方法，
        // 而 CreateProductEntity 在基类 UIHcShopPresenter 上是 private）
        private static MethodInfo FindMethodInHierarchy(Type type, string name)
        {
            for (var c = type; c != null; c = c.BaseType)
            {
                try
                {
                    foreach (var m in c.GetMethods(BF | BindingFlags.DeclaredOnly))
                    {
                        if (m.Name != name) continue;
                        if (m.GetParameters().Length == 1) return m;
                    }
                }
                catch { }
            }
            return null;
        }

        private static object GamelibRepo()
        {
            try
            {
                var domainT = AccessTools.TypeByName("Lily.Domain");
                return domainT?.GetProperty("gamelibProduct",
                    BindingFlags.Public | BindingFlags.Static)?.GetValue(null);
            }
            catch { return null; }
        }
    }
}
