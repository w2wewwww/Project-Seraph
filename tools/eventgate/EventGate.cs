using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Net.Http;
using System.Reflection;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Threading;
using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using HarmonyLib;

namespace Seraph.EventGate
{
    // 活动排期客户端补丁 v1.1（私服专用，官服零注入）。
    //
    // 活动可见性由客户端本地 master 快照的 MasterRelease 窗口闸门控制
    // （Lily.DomainSideEvent.IsOpened / IsInEventPeriod / IsInActivePeriod、
    // Lily.DomainScoreAttackEvent.IsOpened、Lily.DomainEventPickUp.IsOpened），
    // 服务器不下发活动列表，面板的强开/强关/自定义窗口只有叠加到客户端闸门
    // 才能改变游戏内表现。
    //
    // v1.1：仅改 IsOpened 不够 —— 事件菜单走仓储层 FindAllActiveEvent，其后
    // 还有 isDisplayed / canReleaseEvent 道闸门，且未 release 的活动根本不在
    // 仓储结果里。参照 ShopFix 卡池注入模式：
    //   1. FindAllActiveEvent postfix —— 强关的从结果剔除，强开/窗口内的
    //      通过 GetOrNull 取域对象后 Add 进结果（仓库缓存按 master 惰性建）；
    //   2. isDisplayed / canReleaseEvent getter —— 强开放行。
    //
    // 作用域 = lilypad 管理端点（GET /api/admin/events）每行 override 非
    // null 的活动（面板「活动排期」页的排期覆盖列）。仅覆盖时间闸门——挑战
    // 条件（IsClearedChapter 等）保持客户端原生语义，强开 ≠ 免解锁。
    //
    // 私服模式判定与 ShopFix 相同：clientpatch.toml 的 lilypad api_base 指向
    // 本地服务器才注入；运行中切换 profile 15 秒内自动卸载。
    // v2.2：ScoreAttack 战斗体自带 releaseLabel（release.scoreattack_N），
    // 活动强开覆盖不到 → DomainRelease.IsOpened 按强制集合放行；
    // CanChallenge（灰色入口来源）对生效 score 覆盖强制放行。
    // v2.1：恒星扫荡战线（DomainDimension：isOpened + 仓储 current 入口）与
    // 异时层EX（DomainStoryHardModeEx：isOpened / isPlayable）纳入。
    // v2.0：遭遇战（MasterWaveBattle/DomainWaveBattle）纳入 —— 无 IsOpened
    // 闸门，入口挂钩仓储 GetOrNullCurrentWaveBattle（强开注入/强关置空）。
    // v1.9：交易所（DomainLimitedExchangeShop）纳入作用域 —— IsOpened /
    // IsInActivePeriod / GetClosedAt / isDisplayed 四闸门跟随面板排期；
    // 与活动绑定：交易所无自身覆盖时继承父活动覆盖（服务端下发已绑定）。
    // v1.6：作用域变化后清仓储 domainCache（脏标记），尽量让游戏端在
    // 下次查询时按新闸门重建；附仓储查询计数日志用于诊断 UI 缓存。
    // v1.5：作用域变更检测改为全字段签名（v1.4 只比 Mode/Close，漏掉
    // openAt/priority 编辑导致"改了排期不生效"）。
    // v1.4：横幅/顶部当前活动走仓储 topEvent 头部选型（原生"最新优先"），
    // 挂钩 get_topEvent 让覆盖的活动按 priority 赢得头部。
    // v1.3：同样的入口注入扩展到 PickUp 仓储（FindAllVisibleList）与
    // ScoreAttack 仓储（FindAll），注入逻辑泛化为按 kind 共用（RepoFix）。
    // v1.2：FindAllActiveEvent 的结果列表是 Il2Cpp 泛型 List，不能转
    // System IEnumerable（v1.1 的 cast 抛 InvalidCastException），改走反射
    // 枚举（Count + get_Item），Add/Remove 保持反射调用。
    [BepInPlugin("seraph.eventgate", "EventGate", "2.3")]
    public class EventGatePlugin : BasePlugin
    {
        internal static new ManualLogSource Log;
        const BindingFlags BF = BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic;
        const string HarmonyId = "seraph.eventgate";

        private static readonly HashSet<string> _logged = new HashSet<string>();

        // ---- 私服模式判定 ----
        private static string _marker = "127.0.0.1";
        private static bool _installed;
        private static Harmony _hm;
        private static HttpClient _http;
        private static Timer _timer;
        private static string _eventsUrl = "";

        // ---- 作用域：活动 label → 覆盖信息 ----
        private const int OvOpen = 1;
        private const int OvClosed = 2;
        private const int OvWindow = 3;
        private class OvInfo { public int Mode; public long Open; public long Close; public string Kind; public int Priority; }
        private static volatile Dictionary<string, OvInfo> _ov = new Dictionary<string, OvInfo>();
        // 作用域变化后置脏：下次任一仓储查询时清 domainCache，强制按新闸门重建活动对象
        private static volatile bool _dirty;
        private static readonly HashSet<string> _dirtyDone = new HashSet<string>();
        // 仓储查询计数（诊断游戏是否在菜单重开时重新查询；上限防刷日志）
        private static int _repoCalls;
        // v2.2：score 覆盖派生的强制开放战斗 release 标签（release.scoreattack_N）
        private static volatile HashSet<string> _forcedReleases = new HashSet<string>();

        // ---- 反射缓存 ----
        private static readonly Dictionary<Type, PropertyInfo> _piLabel = new Dictionary<Type, PropertyInfo>();

        public override void Load()
        {
            Log = base.Log;
            Log.LogInfo("[EventGate] plugin v2.3 loaded");

            _eventsUrl = Config.Bind("General", "EventsAdminUrl",
                "http://127.0.0.1:8443/api/admin/events",
                "lilypad admin endpoint providing per-event schedule overrides").Value;
            var token = Config.Bind("General", "AdminToken", "",
                "X-Admin-Token value from server config").Value;
            var refresh = Math.Max(5, Config.Bind("General", "RefreshSeconds", 15,
                "override scope refresh interval in seconds").Value);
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
                Log.LogWarning("[EventGate] AdminToken 未配置：作用域为空，插件不会改动任何活动闸门");
            }

            if (PrivateMode())
                Enable();
            else
                Log.LogWarning("[EventGate] 未检测到私服 clientpatch 标志 → 官服模式，本次不注入任何补丁（仅保留模式轮询）");

            _timer = new Timer(_ => { try { ModeTick(); } catch (Exception e) { Log.LogWarning("[EventGate] tick: " + e.Message); } },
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
                Log.LogInfo("[EventGate] 检测到切回私服，恢复注入");
                Enable();
            }
            else if (!priv && _installed)
            {
                Disable();
                Log.LogWarning("[EventGate] 检测到切换到官服 profile：已卸载全部补丁并清空作用域");
            }
            if (priv && _http != null)
                FetchScope();
        }

        private void Enable()
        {
            _installed = true;
            InstallPatches();
            if (_http != null)
                FetchScope();
        }

        private void Disable()
        {
            try { _hm?.UnpatchSelf(); } catch { }
            _ov = new Dictionary<string, OvInfo>();
            _installed = false;
        }

        private void InstallPatches()
        {
            // 时间/状态闸门
            Safe(AccessTools.Method("Lily.DomainSideEvent:IsOpened"), nameof(EventOpenedPostfix), "SideEvent.IsOpened");
            Safe(AccessTools.Method("Lily.DomainSideEvent:IsInEventPeriod"), nameof(EventOpenedPostfix), "SideEvent.IsInEventPeriod");
            Safe(AccessTools.Method("Lily.DomainSideEvent:IsInActivePeriod"), nameof(EventOpenedPostfix), "SideEvent.IsInActivePeriod");
            Safe(AccessTools.Method("Lily.DomainSideEvent:GetEventPeriodCloseAt"), nameof(SideClosePostfix), "SideEvent.GetEventPeriodCloseAt");
            Safe(AccessTools.Method("Lily.DomainScoreAttackEvent:IsOpened"), nameof(EventOpenedPostfix), "ScoreAttack.IsOpened");
            Safe(AccessTools.Method("Lily.DomainScoreAttackEvent:GetCloseAt"), nameof(SideClosePostfix), "ScoreAttack.GetCloseAt");
            Safe(AccessTools.Method("Lily.DomainEventPickUp:IsOpened"), nameof(EventOpenedPostfix), "EventPickUp.IsOpened");
            // 菜单显示/解锁闸门（v1.1：IsOpened 之后还有这两道）
            Safe(AccessTools.Method("Lily.DomainSideEvent:get_isDisplayed"), nameof(EventOpenedPostfix), "SideEvent.isDisplayed");
            Safe(AccessTools.Method("Lily.DomainSideEvent:get_canReleaseEvent"), nameof(EventOpenedPostfix), "SideEvent.canReleaseEvent");
            // 仓储层注入（v1.1：未 release 的活动不在 FindAllActiveEvent 结果里）
            Safe(AccessTools.Method("Lily.DomainSideEventRepository:FindAllActiveEvent"), nameof(FindAllActivePostfix), "Repo.FindAllActiveEvent");
            Safe(AccessTools.Method("Lily.DomainEventPickUpRepository:FindAllVisibleList"), nameof(FindAllVisiblePostfix), "Repo.FindAllVisibleList");
            Safe(AccessTools.Method("Lily.DomainScoreAttackEventRepository:FindAll"), nameof(ScoreFindAllPostfix), "Repo.ScoreAttack.FindAll");
            // v1.4：头部选型（横幅/顶部当前活动）不走 FindAll 结果顺序，
            // 覆盖的活动按优先级赢得 topEvent
            Safe(AccessTools.Method("Lily.DomainSideEventRepository:get_topEvent"), nameof(TopEventPostfix), "Repo.topEvent");
            // 交易所（限定交換所）：与活动绑定的作用域行驱动同款闸门
            Safe(AccessTools.Method("Lily.DomainLimitedExchangeShop:IsOpened"), nameof(EventOpenedPostfix), "ExchangeShop.IsOpened");
            Safe(AccessTools.Method("Lily.DomainLimitedExchangeShop:IsInActivePeriod"), nameof(EventOpenedPostfix), "ExchangeShop.IsInActivePeriod");
            Safe(AccessTools.Method("Lily.DomainLimitedExchangeShop:GetClosedAt"), nameof(SideClosePostfix), "ExchangeShop.GetClosedAt");
            Safe(AccessTools.Method("Lily.DomainLimitedExchangeShop:get_isDisplayed"), nameof(EventOpenedPostfix), "ExchangeShop.isDisplayed");
            // v2.2：战斗体自带 releaseLabel，活动强开不放行它们；
            // CanChallenge 走原生挑战条件链（灰色入口的来源）
            Safe(AccessTools.Method("Lily.DomainRelease:IsOpened"), nameof(ReleaseOpenedPostfix), "DomainRelease.IsOpened");
            Safe(AccessTools.Method("Lily.DomainScoreAttackEvent:get_CanChallenge"), nameof(ScoreCanChallengePostfix), "ScoreAttack.CanChallenge");
            // 遭遇战：无 IsOpened 闸门，入口走仓储当前活动选取
            Safe(AccessTools.Method("Lily.DomainWaveBattleRepository:GetOrNullCurrentWaveBattle"), nameof(RepoWaveCurrentPostfix), "Repo.WaveCurrent");
            // 恒星扫荡战线（dimensionBattle）：isOpened 闸门 + 当前赛季入口
            Safe(AccessTools.Method("Lily.DomainDimension:get_isOpened"), nameof(EventOpenedPostfix), "Dimension.isOpened");
            Safe(AccessTools.Method("Lily.DomainDimensionRepository:get_current"), nameof(DimensionCurrentPostfix), "Repo.DimensionCurrent");
            // 异时层EX（StoryHardModeEx）：isOpened / isPlayable 闸门
            Safe(AccessTools.Method("Lily.DomainStoryHardModeEx:get_isOpened"), nameof(EventOpenedPostfix), "HardModeEx.isOpened");
            Safe(AccessTools.Method("Lily.DomainStoryHardModeEx:get_isPlayable"), nameof(EventOpenedPostfix), "HardModeEx.isPlayable");
        }

        private static void Safe(MethodInfo target, string postfixName, string tag)
        {
            if (target == null) { Log.LogWarning("[EventGate] 未找到目标方法: " + tag); return; }
            try
            {
                var mi = typeof(EventGatePlugin).GetMethod(postfixName,
                    BindingFlags.NonPublic | BindingFlags.Static);
                _hm.Patch(target, postfix: new HarmonyMethod(mi));
                Log.LogInfo("[EventGate] 已挂钩 " + tag);
            }
            catch (Exception e)
            {
                Log.LogWarning($"[EventGate] patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        // ---- 作用域拉取 ----
        private void FetchScope()
        {
            try
            {
                var json = _http.GetStringAsync(_eventsUrl).GetAwaiter().GetResult();
                var next = new Dictionary<string, OvInfo>();
                var extras = new Dictionary<string, List<string>>();
                using var doc = JsonDocument.Parse(json);
                if (doc.RootElement.TryGetProperty("events", out var events))
                {
                    foreach (var e in events.EnumerateArray())
                    {
                        if (!e.TryGetProperty("label", out var lblEl)) continue;
                        var label = lblEl.GetString();
                        if (string.IsNullOrEmpty(label)) continue;
                        if (!e.TryGetProperty("override", out var ovEl) || ovEl.ValueKind != JsonValueKind.Object)
                            continue;
                        if (!ovEl.TryGetProperty("mode", out var modeEl)) continue;
                        var mode = modeEl.GetString();
                        var info = new OvInfo();
                        if (e.TryGetProperty("kind", out var kindEl) && kindEl.ValueKind == JsonValueKind.String)
                            info.Kind = kindEl.GetString();
                        if (e.TryGetProperty("priority", out var priEl) && priEl.ValueKind == JsonValueKind.Number)
                            info.Priority = (int)priEl.GetDouble();
                        if (e.TryGetProperty("extraReleaseLabels", out var exEl) && exEl.ValueKind == JsonValueKind.Array)
                        {
                            var list = new List<string>();
                            foreach (var x in exEl.EnumerateArray())
                            {
                                var s = x.GetString();
                                if (!string.IsNullOrEmpty(s)) list.Add(s);
                            }
                            if (list.Count > 0) extras[label] = list;
                        }
                        switch (mode)
                        {
                            case "open": info.Mode = OvOpen; break;
                            case "closed": info.Mode = OvClosed; break;
                            case "window":
                                info.Mode = OvWindow;
                                if (ovEl.TryGetProperty("openAt", out var oa) && oa.ValueKind == JsonValueKind.String)
                                    info.Open = ParseJstUnix(oa.GetString());
                                if (ovEl.TryGetProperty("closeAt", out var ca) && ca.ValueKind == JsonValueKind.String)
                                    info.Close = ParseJstUnix(ca.GetString());
                                if (info.Open == 0 && info.Close == 0)
                                    info.Mode = OvOpen; // 无边界的窗口覆盖退化为强开
                                break;
                            default:
                                continue; // auto / 未知模式：不下发
                        }
                        next[label] = info;
                    }
                }
                // v1.5：全字段签名比对 —— v1.4 只比 Mode/Close，只改窗口
                // openAt 或 priority 时会被误判"无变化"而保持旧作用域。
                if (Sig(_ov) == Sig(next)) return; // 无变化
                _ov = next;
                _dirty = true; // 通知仓储层清缓存重建
                // v2.2：score 覆盖派生强制开放的战斗 release 标签
                var rel = new HashSet<string>();
                foreach (var kv in next)
                {
                    if (kv.Value.Kind != "score") continue;
                    var m = Regex.Match(kv.Key, "(\\d+)$");
                    if (m.Success) rel.Add("release.scoreattack_" + int.Parse(m.Groups[1].Value));
                }
                foreach (var kv2 in extras)
                    foreach (var s in kv2.Value) rel.Add(s);
                _forcedReleases = rel;
                Log.LogInfo("[EventGate] 作用域刷新: " + next.Count + " 个活动覆盖生效");
            }
            catch (Exception e)
            {
                Log.LogWarning("[EventGate] 作用域拉取失败: " + e.GetType().Name + ": " + e.Message);
            }
        }

        // 作用域全字段签名：label:mode:open:close:priority 的有序拼接
        private static string Sig(Dictionary<string, OvInfo> d)
        {
            return string.Join(";", d.OrderBy(k => k.Key)
                .Select(kv => kv.Key + ":" + kv.Value.Mode + ":" + kv.Value.Open + ":" + kv.Value.Close + ":" + kv.Value.Priority));
        }
        // JST 墙钟 → unix（override 窗口按面板口径为 JST）
        private static long ParseJstUnix(string s)
        {
            if (string.IsNullOrWhiteSpace(s)) return 0;
            if (!DateTime.TryParseExact(s.Trim(), "yyyy-MM-dd HH:mm:ss",
                CultureInfo.InvariantCulture, DateTimeStyles.None, out var t)) return 0;
            return new DateTimeOffset(t, TimeSpan.FromHours(9)).ToUnixTimeSeconds();
        }

        private static long NowUnix() => DateTimeOffset.UtcNow.ToUnixTimeSeconds();

        // ---- 覆盖判定 ----
        private static OvInfo OvOf(string label)
        {
            if (label == null || _ov.Count == 0) return null;
            return _ov.TryGetValue(label, out var ov) ? ov : null;
        }

        private static PropertyInfo LabelPi(Type t)
        {
            lock (_piLabel)
            {
                if (_piLabel.TryGetValue(t, out var pi)) return pi;
                pi = t.GetProperty("label", BF) ?? t.GetProperty("label");
                _piLabel[t] = pi;
                return pi;
            }
        }

        private static string LabelOf(object instance)
        {
            try
            {
                if (instance == null) return null;
                var pi = LabelPi(instance.GetType());
                return pi?.GetValue(instance) as string;
            }
            catch { return null; }
        }

        private static bool Within(OvInfo ov)
        {
            var now = NowUnix();
            if (ov.Open > 0 && now < ov.Open) return false;
            if (ov.Close > 0 && now > ov.Close) return false;
            return true;
        }

        private static void Note(string tag, string msg)
        {
            var key = tag + "|" + msg;
            if (_logged.Add(key))
                Log.LogInfo("[EventGate] " + tag + " → " + msg);
        }

        // IsOpened / IsInEventPeriod / IsInActivePeriod / isDisplayed / canReleaseEvent
        // 通用 postfix：强开=true、强关=false、窗口=窗口内判定
        private static void EventOpenedPostfix(object __instance, ref bool __result)
        {
            if (__instance == null) return;
            var ov = OvOf(LabelOf(__instance));
            if (ov == null) return;
            bool target;
            switch (ov.Mode)
            {
                case OvOpen: target = true; break;
                case OvClosed: target = false; break;
                default: target = Within(ov); break;
            }
            if (__result != target)
            {
                __result = target;
                Note("gate", LabelOf(__instance) + " → " + target);
            }
        }

        // GetEventPeriodCloseAt / GetCloseAt postfix：窗口/强开时抬高闭窗，
        // 让倒计时与列表排序按覆盖后的真实窗口走
        private static void SideClosePostfix(object __instance, ref long __result)
        {
            try
            {
                if (__instance == null) return;
                var ov = OvOf(LabelOf(__instance));
                if (ov == null) return;
                if (ov.Mode == OvClosed) return; // 关闭态不需要展示窗口
                if (ov.Mode == OvWindow && ov.Close == 0)
                {
                    // 长期（无界）：与原生无闭窗活动一致，展示值直接置 0
                    if (__result != 0) { __result = 0; Note("close-none", LabelOf(__instance)); }
                    return;
                }
                long close = ov.Mode == OvWindow
                    ? (ov.Close > 0 ? ov.Close : NowUnix() + 3650L * 86400) // 长期（无界）给 10 年展示窗
                    : NowUnix() + 30L * 86400; // 强开（无界）给 30 天展示窗
                if (__result < close)
                {
                    __result = close;
                    Note("close", LabelOf(__instance) + " → " + close);
                }
            }
            catch { }
        }

        // 仓储层注入共用体：结果修正。强关的剔除；强开/窗口内的若不在结果里
        // （未 release 的活动不会自然出现），经 Get(label) 取域对象后 Add。
        // 窗口外的注入目标跳过，保持窗口语义。kind 匹配作用域行，
        // 三个仓储（SideEvent/PickUp/ScoreAttack）共用本逻辑。
        private static void RepoFix(object __instance, object __result, string kind)
        {
            try
            {
                if (__instance == null || __result == null) return;
                // 诊断：每次仓储查询计数（上限 40 条，防刷日志）
                if (_repoCalls < 40) { _repoCalls++; Note("repo-call#" + _repoCalls, kind); }
                // 作用域变脏后清本仓储 domainCache，强制重建活动对象
                if (_dirty)
                {
                    var tn = __instance.GetType().FullName;
                    if (_dirtyDone.Add(tn))
                    {
                        var dc = __instance.GetType().GetProperty("domainCache", BF);
                        var d = dc?.GetValue(__instance);
                        d?.GetType().GetMethod("Clear")?.Invoke(d, null);
                        Note("cache-clear", tn);
                    }
                }
                if (_ov.Count == 0) return;
                var listType = __result.GetType();
                var addM = listType.GetMethod("Add");
                var removeM = listType.GetMethod("Remove");
                if (addM == null || removeM == null) return;
                var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                if (getM == null) return;

                // Il2Cpp 泛型 List 不能转 System IEnumerable（v1.1 的 cast 会抛
                // InvalidCastException），改走反射枚举：Count + get_Item。
                var getCount = listType.GetProperty("Count");
                var getItem = listType.GetMethod("get_Item");
                if (getCount == null || getItem == null) return;
                int n = (int)getCount.GetValue(__result, null);
                var items = new List<object>(n);
                for (int i = 0; i < n; i++)
                    items.Add(getItem.Invoke(__result, new object[] { i }));

                // 先剔除强关
                var present = new HashSet<string>();
                foreach (var it in items)
                {
                    var lbl = LabelOf(it);
                    if (lbl == null) continue;
                    var ov = OvOf(lbl);
                    if (ov != null && ov.Mode == OvClosed)
                    {
                        removeM.Invoke(__result, new[] { it });
                        Note("repo-remove", lbl);
                        continue;
                    }
                    present.Add(lbl);
                }

                // 再注入强开/窗口内
                foreach (var kv in _ov.ToList())
                {
                    if (kv.Value.Kind != kind) continue;
                    if (kv.Value.Mode == OvClosed) continue;
                    if (present.Contains(kv.Key)) continue;
                    if (kv.Value.Mode == OvWindow && !Within(kv.Value)) continue;
                    object inst = null;
                    try { inst = getM.Invoke(__instance, new object[] { kv.Key }); }
                    catch { inst = null; }
                    if (inst == null) { Note("repo-miss", kv.Key); continue; }
                    addM.Invoke(__result, new[] { inst });
                    Note("repo-add", kv.Key);
                }
            }
            catch (Exception e)
            {
                Note("repo-err", e.GetType().Name + ": " + e.Message);
            }
        }

        // v1.4 头部选型：有生效覆盖（强开/窗口内）的活动按 priority 赢得
        // topEvent —— 顶部横幅/当前活动跟随面板排期，而不是原生"最新优先"。
        // 多个覆盖同时生效时取 priority 最高者（并列取先下发的）。
        private static void TopEventPostfix(object __instance, ref object __result)
        {
            try
            {
                if (__instance == null || _ov.Count == 0) return;
                string best = null;
                int bestP = int.MinValue;
                foreach (var kv in _ov.ToList())
                {
                    if (kv.Value.Kind != "side") continue;
                    if (kv.Value.Mode == OvClosed) continue;
                    if (kv.Value.Mode == OvWindow && !Within(kv.Value)) continue;
                    if (kv.Value.Priority > bestP) { bestP = kv.Value.Priority; best = kv.Key; }
                }
                if (best == null || best == LabelOf(__result)) return;
                var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                if (getM == null) return;
                object inst = null;
                try { inst = getM.Invoke(__instance, new object[] { best }); }
                catch { inst = null; }
                if (inst == null) { Note("top-miss", best); return; }
                __result = inst;
                Note("top", best);
            }
            catch (Exception e)
            {
                Note("top-err", e.GetType().Name + ": " + e.Message);
            }
        }
        // 遭遇战：入口走 GetOrNullCurrentWaveBattle（release 窗口未开时返回
        // null）。强开/窗口内且非当前结果 → Get(label) 注入；强关 → 置 null。
        private static void RepoWaveCurrentPostfix(object __instance, ref object __result)
        {
            try
            {
                if (__instance == null || _ov.Count == 0) return;
                string best = null;
                foreach (var kv in _ov.ToList())
                {
                    if (kv.Value.Kind != "wave") continue;
                    if (kv.Value.Mode == OvClosed) continue;
                    if (kv.Value.Mode == OvWindow && !Within(kv.Value)) continue;
                    best = kv.Key; // 单一当前遭遇战：取第一个生效覆盖
                    break;
                }
                var curLabel = LabelOf(__result);
                if (curLabel != null)
                {
                    var curOv = OvOf(curLabel);
                    if (curOv != null && curOv.Mode == OvClosed)
                    {
                        __result = null;
                        Note("wave-remove", curLabel);
                        return;
                    }
                }
                if (best == null || best == curLabel) return;
                var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                if (getM == null) return;
                object inst = null;
                try { inst = getM.Invoke(__instance, new object[] { best }); }
                catch { inst = null; }
                if (inst == null) { Note("wave-miss", best); return; }
                __result = inst;
                Note("wave-set", best);
            }
            catch (Exception e)
            {
                Note("wave-err", e.GetType().Name + ": " + e.Message);
            }
        }
        // 恒星扫荡战线：当前赛季入口 get_current。强开/窗口内且非当前结果 →
        // GetOrNull(label) 注入；强关 → 置 null（与遭遇战同构）。
        private static void DimensionCurrentPostfix(object __instance, ref object __result)
        {
            try
            {
                if (__instance == null || _ov.Count == 0) return;
                string best = null;
                foreach (var kv in _ov.ToList())
                {
                    if (kv.Value.Kind != "dimension") continue;
                    if (kv.Value.Mode == OvClosed) continue;
                    if (kv.Value.Mode == OvWindow && !Within(kv.Value)) continue;
                    best = kv.Key; // 单一当前赛季：取第一个生效覆盖
                    break;
                }
                var curLabel = LabelOf(__result);
                if (curLabel != null)
                {
                    var curOv = OvOf(curLabel);
                    if (curOv != null && curOv.Mode == OvClosed)
                    {
                        __result = null;
                        Note("dim-remove", curLabel);
                        return;
                    }
                }
                if (best == null || best == curLabel) return;
                var getM = __instance.GetType().GetMethod("GetOrNull", new[] { typeof(string) });
                if (getM == null) return;
                object inst = null;
                try { inst = getM.Invoke(__instance, new object[] { best }); }
                catch { inst = null; }
                if (inst == null) { Note("dim-miss", best); return; }
                __result = inst;
                Note("dim-set", best);
            }
            catch (Exception e)
            {
                Note("dim-err", e.GetType().Name + ": " + e.Message);
            }
        }
        // v2.2：release 求值放行 —— 战斗体（MasterScoreAttackBattle 等）自带
        // releaseLabel，活动事件的强开覆盖不到它们；score 覆盖派生的标签在此放行。
        private static void ReleaseOpenedPostfix(object __instance, ref bool __result)
        {
            if (__result || _forcedReleases.Count == 0) return;
            var lbl = LabelOf(__instance);
            if (lbl == null) return;
            if (_forcedReleases.Contains(lbl))
            {
                __result = true;
                Note("release", lbl);
            }
        }

        // 灰色入口：CanChallenge 走原生挑战条件链（章节进度等），与时间闸门
        // 无关 —— 有生效 score 覆盖时强制放行。
        private static void ScoreCanChallengePostfix(object __instance, ref bool __result)
        {
            if (__result || __instance == null) return;
            var ov = OvOf(LabelOf(__instance));
            if (ov == null || ov.Kind != "score") return;
            if (ov.Mode == OvClosed) return;
            if (ov.Mode == OvWindow && !Within(ov)) return;
            __result = true;
            Note("can-challenge", LabelOf(__instance));
        }
        // SideEvent 仓储：FindAllActiveEvent（GetOrNull 语义由 Get+catch 等价承载）
        private static void FindAllActivePostfix(object __instance, object __result)
            => RepoFix(__instance, __result, "side");

        // PickUp 仓储：FindAllVisibleList
        private static void FindAllVisiblePostfix(object __instance, object __result)
            => RepoFix(__instance, __result, "pickup");

        // ScoreAttack 仓储：FindAll
        private static void ScoreFindAllPostfix(object __instance, object __result)
            => RepoFix(__instance, __result, "score");    }
}
