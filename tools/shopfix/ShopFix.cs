using System;
using System.Collections.Concurrent;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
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
using Il2CppInterop.Runtime;
using Il2CppInterop.Runtime.InteropTypes;
using ExchangeShopTopState = Lily.ExchangeShopTopState;
using DomainShopPresenter = Lily.DomainShopPresenter;
using DomainMultiShopPresenter = Lily.DomainMultiShopPresenter;
using IDomainShopPresenter = Lily.IDomainShopPresenter;
using UIExchangeShop = Lily.UIExchangeShop;
using XIUIExchangeShopCategoryItem = Lily.XIUIExchangeShopCategoryItem;

namespace Seraph.ShopFix
{
    // 卡池 + 礼包合并补丁 v2.0（私服专用，官服零注入）。
    //
    // = 卡池（原 PoolDisplayFix v1.4）=
    // app/start 的 lotteryShop 只是一串 ID（服务器 poolsched/poolwindow 决定成员），
    // 但客户端渲染时还会用自带打包的 MasterRelease 窗口对每个池二次过滤（T2），
    // 官方已结束的池即使被服务器下发也会被本地闸门拦掉；列表构建器（native）在
    // IsOpened 之后还有一道不走任何 getter 的内联过滤，所以在 GetActiveShopList
    // 返回结果上直接补池对象。作用域 = lilypad 管理端点（GET /api/admin/lottery-shops）
    // 里 override 非空的池；customWindow 的行用面板 openAt/closeAt 作客户端窗口值。
    //
    // = 礼包/套组（原 ShopPackDisplayFix v1.12）=
    // 服务器 shopPacks/shopPacksAuto 已按官服 MasterRelease 窗口筛好货架并下发，
    // 但客户端在仓储注册期用本地 master 快照的过期窗口做 IsValidTerm(Product) 闸门
    // （反汇编 DomainGamelibProductRepository::Add 证实），过期 pack 在到达 UI 前就被
    // 拦掉。作用域 = lilypad 管理端点（GET /api/admin/shop-packs）的 active 列表；
    // startdash 系额外享受服务端下发的建号→+7 天真实窗口（静态快照表达不了）。
    //
    // 私服模式判定：clientpatch.toml 的 lilypad api_base 指向本地服务器才注入；
    // 官服模式不打补丁，运行中切换 15 秒内自动卸载。
    [BepInPlugin("seraph.shopfix", "ShopFix", "3.5.1")]
    public class ShopFixPlugin : BasePlugin
    {
        internal static new ManualLogSource Log;
        const BindingFlags BF = BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic;
        const string HarmonyId = "seraph.shopfix";
        private const string JsonTimeFormat = "yyyy-MM-dd HH:mm:ss";

        private static readonly HashSet<string> _logged = new HashSet<string>();

        // ---- 私服模式判定 ----
        private static string _marker = "127.0.0.1";
        private static bool _installed;
        private static Harmony _hm;

        // ---- 卡池作用域 ----
        private struct ScopeInfo { public long Open; public long Close; public bool HasWindow; }
        private static volatile Dictionary<long, ScopeInfo> _poolScope = new Dictionary<long, ScopeInfo>();
        // 自动作用域（服务端 status=open 且无 override 的池）：达限隐藏只作用于这条通道，
        // 手动 override 强开不受抽取上限影响。
        private static volatile HashSet<long> _autoScopeIds = new HashSet<long>();
        private static bool _unblockAll;
        private static readonly HashSet<string> _noPoolLabels = new HashSet<string>();
        private static volatile PoolLabelCache _poolLabelCache;
        private static bool _buildingLabels;
        private static string _lastPoolSig = "";

        private sealed class PoolLabelCache
        {
            internal readonly Dictionary<long, ScopeInfo> Scope;
            internal readonly HashSet<string> Labels;
            internal readonly DateTime CheckedAt;

            internal PoolLabelCache(Dictionary<long, ScopeInfo> scope, HashSet<string> labels, DateTime checkedAt)
            {
                Scope = scope;
                Labels = labels;
                CheckedAt = checkedAt;
            }

            internal bool IsFresh(DateTime now) =>
                (now - CheckedAt).TotalSeconds < (Labels.Count == 0 ? 1 : 10);
        }

        // ---- 礼包作用域 ----
        private static volatile HashSet<long> _packScope = new HashSet<long>();
        // 账号相对窗口（startdash 7d / ワンコイン 72h）：id → [open, close] unix
        private static volatile Dictionary<long, long[]> _packAcct = new Dictionary<long, long[]>();
        private static long _sdOpen;   // startdash 窗口（建号）
        private static long _sdClose;  // startdash 窗口（建号+7d）
        private static string _lastPackSig = "";

        // ---- 反射缓存 ----
        private static MethodInfo _miRepoValidTerm;

        private static HttpClient _http;
        private static Timer _timer;
        private static Timer _clockTimer;
        private static string _poolUrl = "";
        private static string _packUrl = "";
        private static string _eventsUrl = "";
        private static string _exchangeUrl = "";
        private static string _clockUrl = "";
        private static int _clockRefreshSeconds;
        private static int _exchangeScopeFreshSeconds = 45;
        private static int _modeTickRunning;

        public override void Load()
        {
            Log = base.Log;
            Log.LogInfo("[ShopFix] plugin v3.5.1 (服务器日历与存档计时分离) loaded");
            _writeDetailedFileLog = Config.Bind("Diagnostics", "WriteDetailedFileLog", true,
                "额外诊断文件日志；日常使用关闭以避免游戏主线程同步写盘").Value;
            _profileMonthlyEntry = Config.Bind("Diagnostics", "ProfileMonthlyEntry", true,
                "记录每月任务初始化和超过 250ms 的帧耗时").Value;

            _poolUrl = Config.Bind("General", "PoolAdminUrl",
                "http://127.0.0.1:8443/api/admin/lottery-shops",
                "lilypad admin endpoint providing override/window records for lottery shops").Value;
            _packUrl = Config.Bind("General", "PackAdminUrl",
                "http://127.0.0.1:8443/api/admin/shop-packs",
                "lilypad admin endpoint providing the active pack scope").Value;
            _eventsUrl = Config.Bind("General", "EventsAdminUrl",
                "http://127.0.0.1:8443/api/admin/events",
                "lilypad admin endpoint providing per-event schedule overrides").Value;
            var exchangeDefault = Uri.TryCreate(_eventsUrl, UriKind.Absolute, out var eventUri)
                ? new Uri(eventUri, "/api/admin/exchange-shops").ToString()
                : "http://127.0.0.1:8443/api/admin/exchange-shops";
            _exchangeUrl = Config.Bind("General", "ExchangeAdminUrl", exchangeDefault,
                "交换所独立排期接口；不继承卡池或活动的强制开放").Value;
            var clockDefault = Uri.TryCreate(_eventsUrl, UriKind.Absolute, out var clockBase)
                ? new Uri(clockBase, "/api/admin/server-clock").ToString() : "";
            _clockUrl = Config.Bind("General", "ClockAdminUrl", clockDefault,
                "游戏服务器时钟接口；只同步匹配本地 profile 的服务器").Value;
            _clockRefreshSeconds = Math.Max(1, Math.Min(10, Config.Bind("General", "ClockRefreshSeconds", 3,
                "游戏服务器时钟同步间隔（秒）").Value));
            var token = Config.Bind("General", "AdminToken", "",
                "X-Admin-Token value from server config").Value;
            var refresh = Math.Max(5, Config.Bind("General", "RefreshSeconds", 15,
                "scope/mode refresh interval in seconds").Value);
            _exchangeScopeFreshSeconds = (int)Math.Max(30, Math.Min(300, refresh * 3L));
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
                Log.LogWarning("[ShopFix] AdminToken 未配置：作用域为空，插件不会放行任何池/礼包");
            }

            if (PrivateMode())
                Enable();
            else
                Log.LogWarning("[ShopFix] 未检测到私服 clientpatch 标志 → 官服模式，本次不注入任何补丁（仅保留模式轮询）");

            _timer = new Timer(_ => { try { ModeTick(); } catch (Exception e) { Log.LogWarning("[ShopFix] tick: " + e.Message); } },
                null, TimeSpan.FromSeconds(refresh), TimeSpan.FromSeconds(refresh));
            _clockTimer = new Timer(_ =>
            {
                try
                {
                    if (!PrivateMode()) { ServerClockGate.ClearScope(); return; }
                    if (_installed && ServerClockGate.FetchScope()) ModeTick();
                }
                catch (Exception e) { Log.LogWarning("[ServerClock] sync: " + e.GetType().Name); }
            }, null, TimeSpan.FromSeconds(_clockRefreshSeconds), TimeSpan.FromSeconds(_clockRefreshSeconds));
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
            if (Interlocked.CompareExchange(ref _modeTickRunning, 1, 0) != 0) return;
            try
            {
                bool priv = PrivateMode();
                if (priv && !_installed)
                {
                    Log.LogInfo("[ShopFix] 检测到切回私服，恢复注入");
                    Enable();
                }
                else if (!priv && _installed)
                {
                    Disable();
                    Log.LogWarning("[ShopFix] 检测到切换到官服 profile：已卸载全部补丁并清空作用域");
                }
                if (priv && _http != null)
                {
                    FetchPoolScope();
                    FetchPackScope();
                    EventGate.FetchEventScope();
                    ExchangeGate.FetchScope();
                }
            }
            finally { Interlocked.Exchange(ref _modeTickRunning, 0); }
        }

        private void Enable()
        {
            _installed = true;
            InstallPatches();
            EventGate.Install();
            ExchangeGate.Install();
            ServerClockGate.Install();
            EnsureSubWatchdog();
            if (_http != null)
            {
                ServerClockGate.FetchScope();
                FetchPoolScope();
                FetchPackScope();
                EventGate.FetchEventScope();
                ExchangeGate.FetchScope();
            }
        }

        private void Disable()
        {
            try { _hm?.UnpatchSelf(); } catch { }
            ApplyPoolScope(new Dictionary<long, ScopeInfo>());
            ApplyPackScope(new HashSet<long>(), 0, 0, new Dictionary<long, long[]>());
            _packSoldOut = new HashSet<long>();
            EventGate.ClearScope();
            ExchangeGate.ClearScope();
            ServerClockGate.ClearScope();
            _installed = false;
        }

        private void InstallPatches()
        {
            var wbTop = MetadataCache.TypeByName("Lily.WaveBattleTopState")
                ?? MetadataCache.TypeByName("WaveBattleTopState");
            if (wbTop != null)
            {
                Safe(AccessTools.Method(wbTop, "CheckIsPlayable"), nameof(TopCheckPlayablePostfix), "Top.CheckIsPlayable");
                Safe(AccessTools.Method(wbTop, "IsPlayablePeriod"), nameof(TopCheckPlayablePostfix), "Top.IsPlayablePeriod");
            }

            var shop = MetadataCache.TypeByName("Lily.DomainLotteryShop");
            if (shop == null)
            {
                Log.LogWarning("[ShopFix] Lily.DomainLotteryShop 未找到，卡池补丁未安装");
            }
            else
            {
                Safe(AccessTools.Method(shop, "IsOpened"), nameof(PoolOpenedPostfix), "Pool.IsOpened");
                Safe(AccessTools.Method(shop, "IsExpired"), nameof(PoolExpiredPostfix), "Pool.IsExpired");
                Safe(AccessTools.Method(shop, "get_isDisplayed"), nameof(PoolDisplayedPostfix), "Pool.isDisplayed");
                Safe(AccessTools.Method(shop, "GetOpenAt"), nameof(PoolOpenAtPostfix), "Pool.GetOpenAt");
                Safe(AccessTools.Method(shop, "GetCloseAt"), nameof(PoolCloseAtPostfix), "Pool.GetCloseAt");

                var lua = MetadataCache.TypeByName("LuaMethod");
                if (lua != null)
                    Safe(AccessTools.Method(lua, "IsOpened"), nameof(LuaOpenedPostfix), "LuaMethod.IsOpened");

                var repo = MetadataCache.TypeByName("Lily.DomainLotteryShopRepository");
                if (repo != null)
                {
                    foreach (var m in AccessTools.GetDeclaredMethods(repo))
                    {
                        if (m.Name != "GetActiveShopList" && m.Name != "GetAllShopList") continue;
                        var pr = m.GetParameters();
                        if (pr.Length == 0) Safe(m, nameof(ListPostfix0), "GetActiveShopList()");
                        else if (pr.Length == 1) Safe(m, nameof(ListPostfix1), "GetActiveShopList(bool)");
                    }
                }

                // 期限票池自动开启：IsActive postfix 对 scope 内池子强制 active
                // （信任服务器的开放窗口判定；持票判定仍由原生 get_IsForceHide 完成）
                var actRepo = MetadataCache.TypeByName("Lily.DomainActiveLotteryShopRepository")
                    ?? MetadataCache.TypeByName("DomainActiveLotteryShopRepository");
                if (actRepo != null)
                    Safe(AccessTools.Method(actRepo, "IsActive"), nameof(SubIsActiveDiagPostfix), "Sub.isActive");
            }

            var prod = MetadataCache.TypeByName("Lily.DomainGamelibProduct");
            if (prod == null)
            {
                Log.LogWarning("[ShopFix] Lily.DomainGamelibProduct 未找到，礼包补丁未安装");
            }
            else
            {
                Safe(AccessTools.Method(prod, "IsValidTerm"), nameof(PackValidTermPostfix), "Pack.IsValidTerm");
                Safe(AccessTools.Method(prod, "IsPurchasable"), nameof(PackPurchasablePostfix), "Pack.IsPurchasable");
                Safe(AccessTools.Method(prod, "GetOpenAt"), nameof(PackOpenAtPostfix), "Pack.GetOpenAt");
                Safe(AccessTools.Method(prod, "GetCloseAt"), nameof(PackCloseAtPostfix), "Pack.GetCloseAt");
                Safe(AccessTools.Method(prod, "get_isRemainingTimeHidden"), nameof(PackHiddenPostfix), "Pack.isRemainingTimeHidden");
                Safe(AccessTools.Method(prod, "GetTermString"), nameof(PackTermStringPostfix), "Pack.GetTermString");
                var grepo = MetadataCache.TypeByName("Lily.DomainGamelibProductRepository");
                if (grepo != null)
                {
                    var vt = AccessTools.Method(grepo, "IsValidTerm");
                    if (vt != null && vt.GetParameters().Length == 1)
                    {
                        _miRepoValidTerm = vt;
                        Safe(vt, nameof(PackRepoValidTermPostfix), "Pack.Repository.IsValidTerm(Product)");
                    }
                    else if (vt == null)
                    {
                        Log.LogWarning("[ShopFix] 未找到目标方法: Repository.IsValidTerm");
                    }
                }

                // ---- 支付链：游戏内购买按钮 → 本地结算 ----
                _purchaseUrl = _packUrl.EndsWith("shop-packs", StringComparison.Ordinal)
                    ? _packUrl + "/purchase" : _packUrl;
                if (_packUrl.Contains("/api/admin/"))
                {
                    var adminBase = _packUrl.Substring(0, _packUrl.LastIndexOf("/api/admin/", StringComparison.Ordinal));
                    _subConfirmRequestUrl = adminBase + "/api/admin/subscription/confirm-request";
                    _subConfirmStatusUrl = adminBase + "/api/admin/subscription/confirm-status";
                }
                else
                {
                    _subConfirmRequestUrl = "";
                    _subConfirmStatusUrl = "";
                }
                var implWin = MetadataCache.TypeByName("GreeGameLib.PaymentImplWindows")
                    ?? MetadataCache.TypeByName("GreeGameLib.PaymentImplNative")
                    ?? MetadataCache.TypeByName("GreeGameLib.PaymentImpl");
                if (implWin != null)
                {
                    // interop 类型上同名方法有歧义，按参数个数精确匹配
                    SafePrefix(MethodByParams(implWin, "queryOrder", 4), nameof(PayQueryOrderPrefix), "Pay.impl.queryOrder");
                    SafePrefix(MethodByParams(implWin, "submit", 3), nameof(PaySubmitPrefix), "Pay.impl.submit");
                    SafePrefix(MethodByParams(implWin, "querySubmittedOrder", 3), nameof(PayQuerySubmittedPrefix), "Pay.impl.querySubmitted");
                    SafePrefix(MethodByParams(implWin, "confirmPurchaseTransaction", 2), nameof(PayConfirmPrefix), "Pay.impl.confirm");
                    // alert 短路点：queryPurchaseAlert 的全部重载（包装层+impl 层）——
                    // 二次确认查询走不带 Product 的重载，之前只挂 3 参版导致二次查询
                    // 落到原生网关失败（1000 报错）。
                    var payCls = MetadataCache.TypeByName("GreeGameLib.Payment");
                    if (payCls != null)
                    {
                        foreach (var m in AccessTools.GetDeclaredMethods(payCls))
                            if (m != null && m.Name == "queryPurchaseAlert")
                                SafePrefix(m, nameof(PayQueryAlertPrefix), "Pay.wrap.queryAlert(" + m.GetParameters().Length + ")");
                        SafePrefix(MethodByParams(payCls, "confirmPurchaseTransaction", 2), nameof(PayConfirmPrefix), "Pay.confirm");

                    // AgeVerification（verifyAge 的 DATA 解析体）：init 后直接强制 mAgeGroup=3
                    // （ADULT，+0x18 int，反汇编实证）。readAs* 的取值格式/类型不可证，此 postfix
                    // 绕开一切 JSON 格式不确定性；仅私服路径到达（官服零注入）。
                    var ageT = MetadataCache.TypeByName("GreeGameLib.AgeVerification")
                        ?? MetadataCache.TypeByName("AgeVerification");
                    if (ageT != null)
                        Safe(MethodByParams(ageT, "init", 0), nameof(AgeVerifyInitPostfix), "AgeVerify.init");
                    else
                        Log.LogWarning("[ShopFix] AgeVerification 未找到：mAgeGroup 强制未安装");

                    // v2.2.9：FSM.Transition 观测撤掉——Arbor.StateBehaviour.Transition(int,…)
                    // 的 prefix 因参数名不匹配（ nextStateLink vs nextStateID）patch 时抛
                    // HarmonyX 异常，且该方法疑似启动期热路径，风险大于收益。
                    // FSM 转移可见性改由 CheckPurchaseExperience/b__14_1 的 entry+finalizer 承担。

                    // v2.2.5：捕获 verifyAge/registerAge 收到的 onSuccess 委托。实证链：
                    // init 已跑 + mAgeGroup 强制 3 + ExecCallback 返回 True，但下游零日志——
                    // GGL 查表派发对 verifyAge（泛型 registerCallback<T>+transform 注册）
                    // 静默失效。改为改写时自己构造 AgeVerification 并直调捕获的委托，
                    // 绕开查表链路（回调在主线程 th=1，直调安全）。
                    foreach (var cls in new[] { payCls, implWin, implWin.BaseType, implWin.BaseType?.BaseType })
                    {
                        if (cls == null) continue;
                        foreach (var m in AccessTools.GetDeclaredMethods(cls))
                        {
                            if (m == null) continue;
                            if (m.Name == "verifyAge" && m.GetParameters().Length == 2)
                                SafePrefix(m, nameof(VerifyAgeCapturePrefix), "Pay.verifyAge(" + cls.Name + ")");
                            else if (m.Name == "registerAge" && m.GetParameters().Length == 4)
                                SafePrefix(m, nameof(RegisterAgeCapturePrefix), "Pay.registerAge(" + cls.Name + ")");
                        }
                    }
                    }
                    if (implWin != null)
                    {
                        // 覆盖虚分派：客户端可能经基类引用调用，patch 需覆盖继承链
                        // （PaymentImplWindows → PaymentImplNative → PaymentImpl）
                        var implChain = new[] { implWin,
                            MetadataCache.TypeByName("GreeGameLib.PaymentImplNative"),
                            MetadataCache.TypeByName("GreeGameLib.PaymentImpl") };
                        foreach (var cls in implChain)
                        {
                            if (cls == null) continue;
                            foreach (var m in AccessTools.GetDeclaredMethods(cls))
                                if (m != null && m.Name == "queryPurchaseAlert")
                                    SafePrefix(m, nameof(PayQueryAlertPrefix), "Pay.impl.queryAlert(" + cls.Name + "," + m.GetParameters().Length + ")");
                        }
                        SafePrefix(MethodByParams(implWin, "queryPurchaseAlertSetting", 2), nameof(PayQueryAlertSettingPrefix), "Pay.impl.queryAlertSetting");
                        // GGLReceiver 回调桥：native 结果进 C# UI 的必经之路。
                        // doCallback(string json, string type) 先 tracing 拿失败回调格式，
                        // 之后在 prefix 里把 FAILED 改写为 SUCCESS（游戏内购买完成的绕开点）。
                        var ggl = MetadataCache.TypeByName("GreeGameLib.GGLReceiver")
                            ?? MetadataCache.TypeByName("GGLReceiver");
                        if (ggl != null)
                        {
                            foreach (var m in AccessTools.GetDeclaredMethods(ggl))
                                if (m != null && m.Name == "doCallback")
                                    SafePrefix(m, nameof(GGLDoCallbackPrefix), "GGL.doCallback");
                        }
                        else
                            Log.LogWarning("[ShopFix] GGLReceiver 未找到：回调桥 hook 未安装");
                    }
                    // 帧末转移：OnStateLateUpdate 在基类 OniStateBehaviour 声明
                    // （子类未 override，GetDeclaredMethods 查不到）——hook 基类方法，
                    // 每个状态的帧末回调都会触发 prefix（开销仅一个标志检查）。
                    var stLate = MetadataCache.TypeByName("OniState.OniStateBehaviour")
                        ?? MetadataCache.TypeByName("OniStateBehaviour");
                    if (stLate != null)
                        SafePrefix(MethodByParams(stLate, "OnStateLateUpdate", 0), nameof(PayLateUpdatePrefix), "PayLateUpdate");
                    else
                        Log.LogWarning("[ShopFix] OniStateBehaviour 未找到：帧末转移 hook 未安装");
                }
                else
                {
                    Log.LogWarning("[ShopFix] GreeGameLib.PaymentImpl 未找到：游戏内购买 hook 未安装");
                }

                // ---- 订阅链（月費方案）：解锁 Steam 版入口 + 原生流程接私服确认 ----
                var subPres = MetadataCache.TypeByName("Lily.UIHcShopWithSubscriptionPresenter")
                    ?? MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter");
                if (subPres != null)
                {
                    foreach (var name in new[] { "Setup", "Open", "OnStateBegin" })
                        foreach (var m in AccessTools.GetDeclaredMethods(subPres))
                            if (m != null && m.Name == name)
                                Safe(m, nameof(SubUnblockPostfix), "Sub.unblock(" + name + ")");
                }
                else
                    Log.LogWarning("[ShopFix] UIHcShopWithSubscriptionPresenter 未找到：订阅入口解锁未安装");
                var subPres2 = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter");
                if (subPres2 != null && subPres2 != subPres)
                    foreach (var name in new[] { "Setup", "Open", "OnStateBegin" })
                        foreach (var m in AccessTools.GetDeclaredMethods(subPres2))
                            if (m != null && m.Name == name)
                                Safe(m, nameof(SubUnblockPostfix), "Sub.unblock2(" + name + ")");
                var subRepo = MetadataCache.TypeByName("Lily.DomainSubscriptionRepository");
                if (subRepo != null)
                {
                    Safe(MethodByParams(subRepo, "IsValidTerm", 1), nameof(SubRepoValidTermPostfix), "Sub.repo.isValidTerm");
                    SafePrefix(MethodByParams(subRepo, "Sync", 2), nameof(SubSyncPrefix), "Sub.repo.sync");
                }
                else
                    Log.LogWarning("[ShopFix] DomainSubscriptionRepository 未找到：订阅产品播种未安装");
                var statusRepo = MetadataCache.TypeByName("Lily.DomainSubscriptionStatusRepository");
                var subscriptionType = MetadataCache.TypeByName("FlatbufferNative.SubscriptionType");
                if (statusRepo != null && subscriptionType != null)
                    SafePrefix(statusRepo.GetMethod("GetOrNull", BF, null, new[] { subscriptionType }, null),
                        nameof(SubStatusByTypePrefix), "Sub.status.byType");
                // 主数据封锁（MasterBlocker 行 blocker.Subscription，Steam 版 master
                // condition=true 恒封锁）：月费任务页订阅按钮的拦截点。结算已由
                // lilypad 实现，对 blocker.Subscription 强制放行；其余 blocker 不动。
                var blockRepo = MetadataCache.TypeByName("Lily.DomainBlockerRepository");
                if (blockRepo != null)
                    Safe(MethodByParams(blockRepo, "IsBlocking", 1), nameof(SubBlockerRepoPostfix), "Sub.blocker.repo");
                else
                    Log.LogWarning("[ShopFix] DomainBlockerRepository 未找到：订阅封锁解除未安装");
                var blockDom = MetadataCache.TypeByName("Lily.DomainBlocker");
                if (blockDom != null)
                    Safe(MethodByParams(blockDom, "IsBlocking", 1), nameof(SubBlockerDomPostfix), "Sub.blocker.dom");
                // Steam 版构建硬编码门控（反汇编实证）：
                // MonthlyMissionTopState::OnPressedPass +0x10F CALL <共享桩 MOV AL,1; RET>
                // → TEST AL,AL 恒真 → 恒走「無法在Steam版訂閱月費方案」弹窗分支；
                // AL=false 落空路径才是正常流程（onSelectSubscription 回调 + Transition(hcShowStateLink)）。
                // 门控补丁改为按调用上下文临时应用（GatePatchApply/GatePatchRestore）——
                // OnPressedPass 也被标题界面等入口使用，全局补丁会破坏启动流程。
                // 诊断：弹窗已过但点击无反应 —— OnPressedPass(status=null) 静默早退假设。
                // 记录：点击参数 / 状态仓储查询结果 / 月费屏字段 / 支付订阅状态查询入口。
                // [订阅钩子·已验证安全] 门控+产品注入组：崩溃二分确认不含致命钩子（2026-11-15）
                var mmtT = MetadataCache.TypeByName("Lily.MonthlyMissionTopState");
                if (mmtT != null)
                {
                    SafePrefix(AccessTools.Method(mmtT, "OnStateBegin"), nameof(SubMissionStateBeginPrefix), "Sub.missionBegin");
                    SafePrefix(MethodByParams(mmtT, "OnPressedPass", 2), nameof(SubPassDiag2Prefix), "Sub.diag.pass");
                    SafePostfix(MethodByParams(mmtT, "OnPressedPass", 2), nameof(SubPassGateRestorePostfix), "Sub.diag.passRestore");
                    // [diag off] getter 诊断钩子会踩 il2cpp DMD 二次调用 AV（0x1d1fdd），已停用
                }
                // 状态机和订阅状态仓储诊断 hook 已移除。
                if (implWin != null)
                {
                    foreach (var cls in new[] { implWin, MetadataCache.TypeByName("GreeGameLib.Payment") })
                    {
                        if (cls == null) continue;
                        foreach (var m in AccessTools.GetDeclaredMethods(cls))
                            if (m != null && m.Name == "querySubscriptionProductList")
                                SafePrefix(m, nameof(SubQuerySubProductsPrefix), "Sub.qSubProducts(" + cls.Name + ")");
                            // [diag off] querySubscriptionStatus 诊断停用
                    }
                }
                // 加载圈静默死亡根因：订阅 UI（HcShopStateModule）的
                // UpdateSubscriptionProductList 协程走原生异步网关
                // querySubscriptionProductListAsync（与上面同步包装不同名，Steam 版必失败
                // → onFailed → 加载圈消失）。跳过协程，直接注入 dummy 列表 + 完成标志。
                var hcsT = MetadataCache.TypeByName("OniHcShop.HcShopStateModule");
                if (hcsT != null)
                {
                    SafePrefix(MethodByParams(hcsT, "UpdateSubscriptionProductList", 1), nameof(SubUpdateSubProductsPrefix), "Sub.updSubProducts");
                    // 关键注入点：UpdateProductItems 是普通商品处理后确定触发的点 ——
                    // postfix 里同步注入订阅商品 + 置加载完成标志（订阅协程在普通商品
                    // 处理完后静默死亡，等不到原生异步网关）。
                    Safe(MethodByParams(hcsT, "UpdateProductItems", 1), nameof(SubProductItemsPostfix), "Sub.prodItems");
                    // [diag off] hcs 生命周期诊断停用（il2cpp DMD AV 风险）
                }
                else
                    Log.LogWarning("[ShopFix] HcShopStateModule 未找到：订阅产品协程拦截未安装");
                // [diag off] 订阅 async 包装诊断停用
                // 订阅状态机诊断 hook 已移除。
                var hcStateT = MetadataCache.TypeByName("HcShopState") ?? MetadataCache.TypeByName("OniHcShop.HcShopState");
                if (hcStateT != null)
                {
                    SafePrefix(MethodByParams(hcStateT, "OnStateBegin", 0), nameof(SubShopStateBeginPrefix), "Sub.shopStateBeginPrefix");
                }
                else
                    Log.LogWarning("[ShopFix] HcShopState 未找到：订阅标志写入未安装");
                // [订阅钩子·已验证安全] C1 组：mainLC = HcShopMainState.OnLoadComplete prefix（2026-11-15 二分确认安全）
                // HcShopMainState.Setup 探针：订阅直达开关是否传到 Main 状态
                var mainStateT = MetadataCache.TypeByName("HcShopMainState") ?? MetadataCache.TypeByName("OniHcShop.HcShopMainState");
                if (mainStateT != null)
                {
                    // 注意：不要 hook HcShopMainState.Setup（9 参含 2 个 string）——
                    // interop trampoline marshal 字符串会抛 Length<0 并中断原生 Setup
                    // OnLoadComplete 在订阅路径 presenter 为空时必然 NRE（Player.log 实证）
                    // → prefix 检测并跳过，改为强制 FSM 跳转订阅状态节点
                    SafePrefix(MethodByParams(mainStateT, "OnLoadComplete", 0), nameof(SubMainLoadCompletePrefix), "Sub.mainLC");
                }
                // Open() 诊断：postfix 带 __exception，一次拿到 异常/data 状态/弹窗实例数
                var presT2 = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter")
                    ?? MetadataCache.TypeByName("UIHcShopSubscriptionPresenter");
                if (presT2 != null)
                {
                    // [diag off] Open() __exception postfix 停用（签名非法，patch 本就失败）
                    // 订阅状态 OnLoadComplete prefix：弹窗实例未就绪时跳过原生（防 NRE），
                    // 等模块异步加载完成（Sub.modLC）后补调
                    var subT3 = MetadataCache.TypeByName("OniHcShop.HCShopSubscriptionState")
                        ?? MetadataCache.TypeByName("HCShopSubscriptionState");
                    // [订阅钩子·已验证安全] subLC：订阅状态 OnLoadComplete prefix（2026-11-15 二分确认安全）
                    if (subT3 != null)
                    {
                        SafePrefix(MethodByParams(subT3, "OnLoadComplete", 0), nameof(SubSubStateLoadCompletePrefix), "Sub.subLC");
                        // subBegin：OnStateBegin 内原生会同步调 presenter.Open()，
                        // 执行前诊断并修复三处接线（+0xA8 presenter / +0x18 弹窗 / +0x58 data）。
                        // 注意：OnStateBegin 可能继承自基类（MethodByParams 只搜声明 → 02:33 落空），
                        // 改用 AccessTools.Method（遍历基类），并在前缀里做类型守卫。
                        _subStateT = subT3;
                        var osbM = AccessTools.Method(subT3, "OnStateBegin");
                        if (osbM != null)
                            SafePrefix(osbM, nameof(SubSubStateBeginPrefix), "Sub.subBegin");
                        else
                            Log.LogWarning("[ShopFix] subBegin: OnStateBegin not found on " + subT3.Name);
                    }
                    // presenter OnLoadComplete 的 Harmony hook 会导致 IL2CPP 崩溃，不进行包装。
                }
                // [diag off] 订阅弹窗生命周期诊断停用
                // [diag off] Payment 全方法调用跟踪停用（启动热路径，il2cpp DMD AV 风险）

                // ---- v2.4.0：诊断插桩全部移除 ----
                // 转储实证：Harmony 包装的 OniHcShop.*State.OnComplete 经 DMD 逆向包装在
                // il2cpp 二次调用时抛 ExecutionEngineException（coreclr AV，0x1d1fdd）——
                // 状态类与 Payment 层跟踪 hook 一律不装，只保留功能性 hook。
                Log.LogInfo("[ShopFix] 补丁完成（私服模式）");
            }
        }

        // ---- 支付链 hook：游戏内购买按钮 → 本地结算 ----
        // queryOrder 前缀同步调用本地 admin purchase 端点完成真实结算
        // （钱包+礼物盒+限购台账），然后构造"已购买"Order 交给客户端状态机，
        // 跳过 native 支付网关（cpprest）。submit/轮询/confirm 全部假成功。
        private static string _purchaseUrl;
        private static string _subConfirmRequestUrl = "";
        private static string _subConfirmStatusUrl = "";

        // interop 类型上同名方法有歧义（AmbiguousMatch），按声明方法名+参数个数精确匹配
        private static MethodInfo MethodByParams(Type type, string name, int paramCount)
        {
            return MetadataCache.MethodByParams(type, name, paramCount);
        }

        private void SafePrefix(MethodInfo target, string prefixName, string tag)
        {
            if (target == null) { Log.LogWarning("[ShopFix] 未找到目标方法: " + tag); return; }
            try
            {
                var mi = typeof(ShopFixPlugin).GetMethod(prefixName,
                    BindingFlags.NonPublic | BindingFlags.Static);
                _hm.Patch(target, prefix: new HarmonyMethod(mi));
                Log.LogInfo("[ShopFix] 已前缀挂钩 " + tag);
            }
            catch (Exception e)
            {
                Log.LogWarning($"[ShopFix] prefix patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        private static void Safe(MethodInfo target, string postfixName, string tag)
        {
            if (target == null) { Log.LogWarning("[ShopFix] 未找到目标方法: " + tag); return; }
            try
            {
                var mi = typeof(ShopFixPlugin).GetMethod(postfixName,
                    BindingFlags.NonPublic | BindingFlags.Static);
                _hm.Patch(target, postfix: new HarmonyMethod(mi));
                Log.LogInfo("[ShopFix] 已挂钩 " + tag);
            }
            catch (Exception e)
            {
                Log.LogWarning($"[ShopFix] patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        // Open() 诊断 postfix：即使原生抛异常也会执行（__exception 注入），
        // 一次输出 异常/data 状态/场景中订阅弹窗实例数——替代多轮试错
        private static object _subBehaviour;
        private static DateTime _subBehAt = DateTime.MinValue;
        // mainLC 登记的待执行跳转：等弹窗就绪后再进订阅状态
        private static object _pendingFsm;
        private static object _pendingTarget;
        private static DateTime _pendingAt = DateTime.MinValue;

        // ---- 订阅弹窗补调看门狗 ----
        // modLC（presenter.OnLoadComplete 的 Harmony postfix）已被证实包装即崩
        //（coreclr AV 0x1d1fdd，2026-11-15 二分定位），补调改由托管 MonoBehaviour
        // 每帧轮询实现：不包装任何 il2cpp 方法，只读指针 + 反射调用。
        private static UnityEngine.GameObject _watchdogGo;

        private static void EnsureSubWatchdog()
        {
            if (_watchdogGo != null) return;
            try
            {
                Il2CppInterop.Runtime.Injection.ClassInjector.RegisterTypeInIl2Cpp<SubWatchdog>();
                _watchdogGo = new UnityEngine.GameObject("ShopFixSubWatchdog");
                UnityEngine.Object.DontDestroyOnLoad(_watchdogGo);
                _watchdogGo.AddComponent<SubWatchdog>();
                Note("Sub.watchdog", "installed");
            }
            catch (Exception e) { Note("Sub.watchdog", "install ERR " + e.Message); }
        }

        // 构造订阅类 Product（JSON 走原生 .ctor(string) 解析）直接喂给订阅仓储的
        // Update —— 绕过 GenerateDummyProductList 的未知过滤与 Gamelib 缓存缺订阅
        // 商品的问题（13:32 实测：缓存仅 7 条且无 type=2）。
        private static void PopulateSubscriptionRepoFromGamelib(object repo, string tag)
        {
            try
            {
                var prodT = MetadataCache.TypeByName("GreeGameLib.Product") ?? MetadataCache.TypeByName("Product");
                if (prodT == null) { Note(tag, "Product type not found"); return; }
                // il2cpp List<Product> 类型：从 Gamelib 缓存列表拿现成类型
                System.Type listT = null;
                var domT = MetadataCache.TypeByName("Lily.Domain") ?? MetadataCache.TypeByName("Domain");
                var gp = domT != null ? AccessTools.Property(domT, "gamelibProduct")?.GetValue(null) : null;
                if (gp != null)
                {
                    var all = AccessTools.Method(gp.GetType(), "get_allProductList")?.Invoke(gp, null);
                    listT = all?.GetType();
                }
                if (listT == null) { Note(tag, "no il2cpp List type source"); return; }
                var picked = Activator.CreateInstance(listT);
                var addM = picked.GetType().GetMethod("Add");
                var specs = new[]
                {
                    new[] { "115094001", "月額ライトパス", "600" },
                    new[] { "115094002", "月額プレミアムパス", "2900" }
                };
                int hits = 0;
                foreach (var sp in specs)
                {
                    var json = "{\"product_id\":\"" + sp[0] + "\",\"name\":\"" + sp[1] + "\",\"description\":\"" + sp[1]
                        + "\",\"price\":\"" + sp[2] + "\",\"price_tier\":\"" + sp[2] + "\",\"formatted_price\":\"¥" + sp[2]
                        + "\",\"charge_gem\":\"0\",\"free_gem\":\"0\",\"bonus_gem\":\"0\",\"total_gem\":\"0\","
                        + "\"campaign_type\":\"0\",\"campaign_mode\":\"0\",\"consumable\":\"0\","
                        + "\"currency\":\"JPY\",\"currency_code\":\"JPY\",\"priority\":\"90\","
                        + "\"product_type\":\"2\",\"start_datetime\":\"\",\"end_datetime\":\"\","
                        + "\"limited_datetime\":\"\",\"limited_count\":\"0\"}";
                    var p = Activator.CreateInstance(prodT, json);
                    if (p == null) { Note(tag, "Product ctor failed for " + sp[0]); continue; }
                    addM.Invoke(picked, new[] { p });
                    hits++;
                }
                var upd = AccessTools.Method(repo.GetType(), "Update");
                upd?.Invoke(repo, new[] { picked });
                var pl = AccessTools.Method(repo.GetType(), "get_productList")?.Invoke(repo, null);
                var pc = pl?.GetType().GetProperty("Count")?.GetValue(pl);
                Note(tag, "constructed products=" + hits + " → repo.productList.Count=" + pc);
            }
            catch (Exception e) { Note(tag, "populate ERR " + e.Message); }
        }

        private static void SubWatchdogTick()
        {
            try
            {
                if (!_installed) return;
                ServerClockGate.Tick();
                ReportMonthlyPerformance();
                ExchangeGate.TickView();
                if (_nativeSubscriptionState != null && _nativeEntityObserved != IntPtr.Zero)
                {
                    var current = _nativeSubscriptionState.stateMachine?.currentState;
                    bool active = current != null && current.Pointer == _nativeSubscriptionState.state.Pointer;
                    _nativeDialogPresentation.Tick(active);
                    if (!active && _nativeDialogPresentation.IsHidden)
                    {
                        _dlgWatchUntil = DateTime.MinValue;
                        _nativeEntityObserved = IntPtr.Zero;
                        _nativeDataObserved = IntPtr.Zero;
                        _nativeEntityDialog = IntPtr.Zero;
                        Note("Sub.entity", "native state exited; dialog animation completed");
                    }
                }
                // Retry only Entity binding/display setup; the native module owns alpha, scale and animation.
                if (DateTime.UtcNow < _dlgWatchUntil && _lastDlgObj != null && DateTime.UtcNow >= _dlgWatchNext)
                {
                    _dlgWatchNext = DateTime.UtcNow.AddSeconds(2);
                    try
                    {
                        var go = (_lastDlgObj as UnityEngine.Component)?.gameObject;
                        var cg = go != null ? go.GetComponent<UnityEngine.CanvasGroup>() : null;
                        float cgA = cg != null ? cg.alpha : -1f;
                        Note("Sub.subBegin", "dlgWatch: activeSelf=" + (go == null ? "null" : go.activeSelf.ToString())
                            + " activeInHierarchy=" + (go == null ? "null" : go.activeInHierarchy.ToString())
                            + " alpha=" + cgA.ToString("0.##")
                            + " children=" + (go == null ? -1 : go.transform.childCount));
                        ApplyNativeDialogFixes();
                    }
                    catch { }
                }
                // ---- 延迟跳转：等弹窗实例就绪后再进订阅状态 ----
                if (_pendingFsm != null && _pendingTarget != null)
                {
                    var earlyPtrP = (_earlyPresenter as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                    var pendingDlgPtr = earlyPtrP != IntPtr.Zero
                        ? System.Runtime.InteropServices.Marshal.ReadIntPtr(earlyPtrP, 0x18) : IntPtr.Zero;
                    // 就绪 = 原生 Load 加载的真实例（带图集）出现；prefab 资产不算就绪
                    var dlgReady = pendingDlgPtr != IntPtr.Zero && pendingDlgPtr != _assetDlgPtr;
                    if (dlgReady)
                    {
                        var fsmP = _pendingFsm; var tgtP = _pendingTarget;
                        _pendingFsm = null; _pendingTarget = null;
                        var tmiP = fsmP.GetType().GetMethods().FirstOrDefault(mm =>
                            mm.Name == "Transition" && mm.GetParameters().Length == 1
                            && mm.GetParameters()[0].ParameterType.Name == "State");
                        var okP = tmiP?.Invoke(fsmP, new[] { tgtP });
                        Note("Sub.mainLC", "deferred transition executed ok=" + okP);
                    }
                    else if ((DateTime.UtcNow - _pendingAt).TotalSeconds > 3)
                    {
                        var fsmP = _pendingFsm; var tgtP = _pendingTarget;
                        _pendingFsm = null; _pendingTarget = null;
                        // 保底：原生 Load 60s 未完成（协程可能死亡）→ Instantiate 资产
                        //（sprite=NULL 无图集，可见性差但可交互）接线后再跳转
                        try
                        {
                            var clone = InstantiateDialogClone("Sub.mainLC");
                            var clonePtr = (clone as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                            if (clone != null && clonePtr != IntPtr.Zero && earlyPtrP != IntPtr.Zero)
                            {
                                System.Runtime.InteropServices.Marshal.WriteIntPtr(earlyPtrP, 0x18, clonePtr);
                                Note("Sub.mainLC", "timeout fallback: instantiated clone wired into presenter+0x18");
                                ReparentCloneToMissionCanvas(clone, "Sub.mainLC");
                            }
                        }
                        catch (Exception te) { Note("Sub.mainLC", "timeout fallback ERR " + te.Message); }
                        var tmiP = fsmP.GetType().GetMethods().FirstOrDefault(mm =>
                            mm.Name == "Transition" && mm.GetParameters().Length == 1
                            && mm.GetParameters()[0].ParameterType.Name == "State");
                        var okP = tmiP?.Invoke(fsmP, new[] { tgtP });
                        Note("Sub.mainLC", "fallback (default path, 3s) → force ok=" + okP);
                    }
                    return;
                }
                if (_subBehaviour == null) return;
                // 暂存超时（60s）：presenter/弹窗始终未就绪则放弃，防止陈旧引用
                if ((DateTime.UtcNow - _subBehAt).TotalSeconds > 60)
                {
                    _subBehaviour = null;
                    Note("Sub.subLC", "deferred OnLoadComplete dropped (timeout 60s)");
                    return;
                }
                var earlyPtr = (_earlyPresenter as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                if (earlyPtr == IntPtr.Zero) return;
                var dlg = System.Runtime.InteropServices.Marshal.ReadIntPtr(earlyPtr, 0x18);
                if (dlg == IntPtr.Zero) return; // 弹窗 prefab 仍在异步加载
                var beh = _subBehaviour;
                _subBehaviour = null;
                var m = AccessTools.Method(beh.GetType(), "OnLoadComplete");
                m?.Invoke(beh, null);
                Note("Sub.subLC", "watchdog: dialog ready → deferred subscription OnLoadComplete invoked");
            }
            catch (Exception e) { Note("Sub.subLC", "watchdog ERR " + e.Message); }
        }

        private sealed class SubWatchdog : UnityEngine.MonoBehaviour
        {
            public SubWatchdog(IntPtr ptr) : base(ptr) { }
            public SubWatchdog() : base(Il2CppInterop.Runtime.Injection.ClassInjector.DerivedConstructorPointer<SubWatchdog>())
            {
                Il2CppInterop.Runtime.Injection.ClassInjector.DerivedConstructorBody(this);
            }
            private void Update() { SubWatchdogTick(); }
        }

        private static bool SubSubStateLoadCompletePrefix(object __instance)
        {
            if (NativeDialogMode) return true; // 原生模式：不暂存，原生 OnLoadComplete 直接执行
            try
            {
                if (!_installed || __instance == null) return true;
                var subPtr = (__instance as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                if (subPtr == IntPtr.Zero) return true;
                var presPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(subPtr, 0xA8);
                if (presPtr == IntPtr.Zero)
                {
                    // presenter 尚未写入订阅状态（强跳路径时序）→ 也暂存，防原生
                    // OnLoadComplete → presenter.Open() 在 _uiInstance(+0x18) 为空时 NRE
                    _subBehaviour = __instance;
                    _subBehAt = DateTime.UtcNow;
                    Note("Sub.subLC", "presenter not wired yet → defer native subscription OnLoadComplete");
                    return false;
                }
                var uiInst = System.Runtime.InteropServices.Marshal.ReadIntPtr(presPtr, 0x18);
                if (uiInst != IntPtr.Zero)
                {
                    // 弹窗就绪 → 原生执行；但放行前仍校验三处接线（prefab 资产/字段空等）
                    EnsureSubWiring(subPtr);
                    return true;
                }
                // 未就绪：跳过原生（防 NRE），等模块加载完成后补调
                _subBehaviour = __instance;
                _subBehAt = DateTime.UtcNow;
                Note("Sub.subLC", "dialog not ready → defer native subscription OnLoadComplete");
                return false;
            }
            catch { return true; }
        }

        // 订阅状态三处接线（+0xA8 presenter / +0x18 弹窗 / +0x58 data）校验与修复。
        // mainLC 接线的"弹窗实例"若来自 FindObjectsOfTypeAll 可能是 prefab 资产
        //（scene 无效），此处校验并优先换用场景克隆。由 subLC（OnLoadComplete 放行前）
        // 与 subBegin（OnStateBegin 前缀）共用——原生 Open 两条路径都会经过。
        private static void EnsureSubWiring(IntPtr subPtr)
        {
            try
            {
                var earlyPtr = (_earlyPresenter as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                var curPres = System.Runtime.InteropServices.Marshal.ReadIntPtr(subPtr, 0xA8);
                Note("Sub.subBegin", string.Format("pres=0x{0:X} early=0x{1:X}", curPres.ToInt64(), earlyPtr.ToInt64()));
                var usePres = curPres != IntPtr.Zero ? curPres : earlyPtr;
                if (usePres == IntPtr.Zero) { Note("Sub.subBegin", "no presenter anywhere → let native run (will NRE)"); return; }
                if (curPres == IntPtr.Zero)
                {
                    System.Runtime.InteropServices.Marshal.WriteIntPtr(subPtr, 0xA8, usePres);
                    Note("Sub.subBegin", "early presenter wired into sub+0xA8");
                }
                // 弹窗实例校验：无效场景（prefab 资产）→ 换场景克隆
                var dlgT = MetadataCache.TypeByName("Lily.UISubscriptionPlanDialog")
                    ?? MetadataCache.TypeByName("UISubscriptionPlanDialog");
                var castM = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                Func<IntPtr, object> wrapDlg = p =>
                {
                    try { return p == IntPtr.Zero || dlgT == null ? null : Activator.CreateInstance(dlgT, p); }
                    catch { return null; }
                };
                var curDlg = System.Runtime.InteropServices.Marshal.ReadIntPtr(usePres, 0x18);
                var curDlgObj = wrapDlg(curDlg) as UnityEngine.Component;
                var dlgValid = curDlgObj != null && curDlgObj.gameObject != null && curDlgObj.gameObject.scene.IsValid();
                if (!dlgValid && dlgT != null)
                {
                    var found = UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(dlgT));
                    foreach (var f in found)
                    {
                        try
                        {
                            var comp = f as UnityEngine.Component;
                            if (comp == null || comp.gameObject == null || !comp.gameObject.scene.IsValid()) continue;
                            var inst = castM?.MakeGenericMethod(dlgT).Invoke(f, null);
                            var p2 = (inst as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                            if (p2 == IntPtr.Zero) continue;
                            System.Runtime.InteropServices.Marshal.WriteIntPtr(usePres, 0x18, p2);
                            Note("Sub.subBegin", "plan dialog rewired to scene clone (" + comp.gameObject.name + ")");
                            curDlg = p2;
                            curDlgObj = wrapDlg(p2) as UnityEngine.Component;
                            dlgValid = curDlgObj != null;
                            break;
                        }
                        catch { }
                    }
                }
                var presenterType = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter");
                var activePresenter = Activator.CreateInstance(presenterType, usePres);
                var activeData = presenterType.GetProperty("data", BF)?.GetValue(activePresenter) as Il2CppObjectBase
                    ?? throw new InvalidOperationException("active subscription presenter has no Data");
                _nativeSubscriptionPresenter = activePresenter;
                _subData = activeData;
                var data = activeData.Pointer;
                Note("Sub.subBegin", string.Format("before Open: dlg=0x{0:X} valid={1} data=0x{2:X}",
                    curDlg.ToInt64(), dlgValid, data.ToInt64()));
                // 一次性深度诊断：弹窗视觉结构 + 仓储数据到达情况（逐探针容错）
                try
                {
                    if (curDlgObj != null)
                    {
                        var go0 = curDlgObj.gameObject;
                        var rt = go0.transform as UnityEngine.RectTransform;
                        float cgAlpha = -2f; bool hasCv = false;
                        try
                        {
                            var cgT2 = MetadataCache.TypeByName("UnityEngine.CanvasGroup");
                            var cg0 = cgT2 != null ? go0.GetComponent(Il2CppType.From(cgT2)) : null;
                            if (cg0 != null)
                            {
                                var av = cg0.GetType().GetProperty("alpha")?.GetValue(cg0);
                                cgAlpha = av == null ? -1f : (float)av;
                            }
                            else cgAlpha = -1f;
                        }
                        catch (Exception e1) { Note("Sub.subBegin", "cg probe ERR " + e1.Message); }
                        try
                        {
                            var cvT2 = MetadataCache.TypeByName("UnityEngine.Canvas");
                            hasCv = cvT2 != null && go0.GetComponent(Il2CppType.From(cvT2)) != null;
                        }
                        catch { }
                        Note("Sub.subBegin", string.Format("dlgStruct: children={0} canvas={1} cgAlpha={2} size={3}x{4} pos={5},{6}",
                            go0.transform.childCount,
                            hasCv, cgAlpha,
                            rt == null ? -1 : rt.sizeDelta.x, rt == null ? -1 : rt.sizeDelta.y,
                            rt == null ? 0 : rt.anchoredPosition.x, rt == null ? 0 : rt.anchoredPosition.y));
                        // 前 5 个子物体名 + 激活态（看内容层是否存在/激活）
                        try
                        {
                            var names = "";
                            int n = Math.Min(5, go0.transform.childCount);
                            for (int ci = 0; ci < n; ci++)
                            {
                                var ch = go0.transform.GetChild(ci);
                                names += ch.name + (ch.gameObject.activeSelf ? "*" : "") + " ";
                            }
                            Note("Sub.subBegin", "dlgChildren: " + names.Trim());
                        }
                        catch { }
                    }
                }
                catch (Exception de1) { Note("Sub.subBegin", "dlgStruct ERR " + de1.Message); }
                try
                {
                    var dT2 = _subData?.GetType();
                    MemberInfo scM2 = dT2?.GetProperty("showcase", BF);
                    scM2 = scM2 ?? dT2?.GetField("showcase", BF);
                    var repo2 = scM2 is PropertyInfo pi2 ? pi2.GetValue(_subData) : (scM2 is FieldInfo fi2 ? fi2.GetValue(_subData) : null);
                    if (repo2 != null)
                    {
                        var pl2 = AccessTools.Method(repo2.GetType(), "get_productList")?.Invoke(repo2, null);
                        var cnt2 = pl2?.GetType().GetProperty("Count")?.GetValue(pl2);
                        // 关键：UI 读的是这个实例的仓储——若为空（pass2 灌的可能不是同一实例）
                        // 就地补灌 dummy 列表，否则空方案列表会让弹窗渲染挂死（03:23 实测）
                        if (cnt2 is int cn2 && cn2 == 0)
                        {
                            try
                            {
                                RewriteSubscriptionMasterIds();
                                PopulateSubscriptionRepoFromGamelib(repo2, "Sub.subBegin");
                                pl2 = AccessTools.Method(repo2.GetType(), "get_productList")?.Invoke(repo2, null);
                                cnt2 = pl2?.GetType().GetProperty("Count")?.GetValue(pl2);
                                Note("Sub.subBegin", "repoState: empty → repopulated in place, Count=" + cnt2);
                            }
                            catch (Exception re2) { Note("Sub.subBegin", "repopulate ERR " + re2.Message); }
                        }
                        var blk2 = AccessTools.Method(repo2.GetType(), "get_isBlock")?.Invoke(repo2, null);
                        Note("Sub.subBegin", "repoState: productList.Count=" + cnt2 + " isBlock=" + blk2);
                    }
                    else Note("Sub.subBegin", "repoState: showcase null on Data");
                }
                catch (Exception de2) { Note("Sub.subBegin", "repoState ERR " + de2.Message); }
                // 启动 60s 弹窗激活状态观察（Open 执行后弹窗是否真的显示）
                if (dlgValid && curDlgObj != null)
                {
                    _lastDlgObj = curDlgObj;
                    _dlgWatchUntil = DateTime.UtcNow.AddSeconds(60);
                    _dlgWatchNext = DateTime.UtcNow.AddSeconds(1);
                    // 先准备 Steam 可渲染宿主，再绑定 Entity 并使用原生 In/Out。
                    PresentNativeDialogUnderRoot();
                    ApplyNativeDialogFixes();
                }
            }
            catch (Exception e) { Note("Sub.subBegin", "ERR " + e.Message); }
        }

        private static bool SubSubStateBeginPrefix(object __instance)
        {
            if (NativeDialogMode) return true; // 原生模式：不接线、不强制 Open
            if (!_installed || __instance == null) return true;
            // OnStateBegin 可能解析到基类方法（所有商店状态共用）→ 只对订阅状态生效
            if (_subStateT == null || !_subStateT.IsInstanceOfType(__instance)) return true;
            var subPtr = (__instance as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
            if (subPtr != IntPtr.Zero) EnsureSubWiring(subPtr);
            return true;
        }

        private static void SafePostfix(MethodInfo target, string postfixName, string tag)
            => Safe(target, postfixName, tag);

        // ---- 卡池作用域拉取 ----
        private void FetchPoolScope()
        {
            try
            {
                var json = _http.GetStringAsync(_poolUrl).GetAwaiter().GetResult();
                var next = new Dictionary<long, ScopeInfo>();
                var autoIds = new HashSet<long>();
                using var doc = JsonDocument.Parse(json);
                if (doc.RootElement.TryGetProperty("shops", out var shops))
                {
                    foreach (var el in shops.EnumerateArray())
                    {
                        try
                        {
                            long id = 0;
                            if (el.TryGetProperty("id", out var idv) && idv.ValueKind == JsonValueKind.Number) id = idv.GetInt64();
                            if (id == 0) continue;
                            // 自动通道：服务端按官方 MasterRelease 窗口判定的 open 池直接入册，
                            // upcoming/ended 永不入册 —— 新池随官方排期自动出现/下架，无需手动登记。
                            bool autoOpen = el.TryGetProperty("status", out var st) &&
                                st.ValueKind == JsonValueKind.String && st.GetString() == "open";
                            bool hasOv = el.TryGetProperty("override", out var ov) &&
                                ov.ValueKind == JsonValueKind.String && !string.IsNullOrEmpty(ov.GetString());
                            if (!autoOpen && !hasOv) continue;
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
                            if (autoOpen && !hasOv) autoIds.Add(id);
                        }
                        catch { }
                    }
                }
                ApplyPoolScope(next);
                _autoScopeIds = autoIds;
            }
            catch (Exception e)
            {
                if (_poolScope.Count > 0)
                    Log.LogWarning("[ShopFix] 卡池作用域拉取失败，已清空放行集合: " + e.Message);
                ApplyPoolScope(new Dictionary<long, ScopeInfo>());
                _autoScopeIds = new HashSet<long>();
            }
        }

        private void ApplyPoolScope(Dictionary<long, ScopeInfo> next)
        {
            _poolScope = next;
            _poolLabelCache = null;
            var sb = new StringBuilder();
            foreach (var kv in next) sb.Append(kv.Key).Append(',');
            var sig = sb.ToString();
            if (sig != _lastPoolSig)
            {
                _lastPoolSig = sig;
                Log.LogInfo($"[ShopFix] 卡池作用域已更新({next.Count})：[{sig.TrimEnd(',')}]");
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

        // 服务端 GET 行内窗口字符串统一为 JST 墙钟（master UTC0 行已由服务器
        // +9h 转换；override 窗口本身按官服 JST 输入），按固定 +9 转 unix 秒。
        private static long ParseJSTWall(string s)
        {
            if (string.IsNullOrEmpty(s)) return 0;
            try
            {
                s = s.Replace('/', '-');
                var dt = DateTime.ParseExact(s, JsonTimeFormat, CultureInfo.InvariantCulture,
                    DateTimeStyles.None);
                return new DateTimeOffset(dt, TimeSpan.FromHours(9)).ToUnixTimeSeconds();
            }
            catch { return 0; }
        }

        // ---- 礼包作用域拉取 ----
        // 售罄礼包集合（limitedCount>0 且 purchased>=limitedCount，来自作用域响应）：
        // 作用域只是"不再强制放行"，作用域外的包会回落原生状态（原生窗口开着仍显示），
        // 因此售罄包需要主动 deny（IsPurchasable/IsValidTerm 强制 false）才真正下架。
        private static HashSet<long> _packSoldOut = new HashSet<long>();

        private void FetchPackScope()
        {
            try
            {
                var json = _http.GetStringAsync(_packUrl).GetAwaiter().GetResult();
                var next = new HashSet<long>();
                var soldOut = new HashSet<long>();
                var acct = new Dictionary<long, long[]>();
                long sdOpen = 0, sdClose = 0;
                using var doc = JsonDocument.Parse(json);
                var root = doc.RootElement;
                if (root.TryGetProperty("startdashOpenAt", out var so)) sdOpen = so.GetInt64();
                if (root.TryGetProperty("startdashCloseAt", out var sc)) sdClose = sc.GetInt64();
                if (root.TryGetProperty("packs", out var packs) &&
                    packs.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in packs.EnumerateArray())
                    {
                        try
                        {
                            if (!long.TryParse(el.GetProperty("productId").GetString(), out var id) || id == 0)
                                continue;
                            // 售罄判定：limitedCount>0 且 purchased>=limitedCount
                            long lc = 0, pu = 0;
                            if (el.TryGetProperty("limitedCount", out var lcv) && lcv.ValueKind == JsonValueKind.Number) lc = lcv.GetInt64();
                            if (el.TryGetProperty("purchased", out var puv) && puv.ValueKind == JsonValueKind.Number) pu = puv.GetInt64();
                            if (lc > 0 && pu >= lc) soldOut.Add(id);
                            long? rowOpen = null, rowClose = null;
                            if (el.TryGetProperty("openAt", out var ro) && ro.ValueKind == JsonValueKind.String)
                                rowOpen = ParseJSTWall(ro.GetString());
                            if (el.TryGetProperty("closeAt", out var rc) && rc.ValueKind == JsonValueKind.String)
                                rowClose = ParseJSTWall(rc.GetString());
                            // 有真实窗口的包（override 自定义窗口 / master 带日期窗口）：
                            // 闭窗即真实截止，供倒计时展示；开窗可选。
                            if (rowClose.HasValue && rowClose.Value > 0)
                                acct[id] = new[] { rowOpen ?? 0, rowClose.Value };
                            // 账号相对窗口（startdash / ワンコイン）最精确，覆盖行内值
                            if (el.TryGetProperty("accountCloseAt", out var ac) &&
                                ac.ValueKind == JsonValueKind.Number && ac.GetInt64() > 0)
                            {
                                var open = el.TryGetProperty("accountOpenAt", out var ao) &&
                                    ao.ValueKind == JsonValueKind.Number ? ao.GetInt64() : 0;
                                acct[id] = new[] { open, ac.GetInt64() };
                            }
                        }
                        catch { }
                    }
                }
                if (root.TryGetProperty("active", out var arr) &&
                    arr.ValueKind == JsonValueKind.Array)
                {
                    foreach (var el in arr.EnumerateArray())
                    {
                        if (long.TryParse(el.GetString(), out var id) && id != 0) next.Add(id);
                    }
                }
                ApplyPackScope(next, sdOpen, sdClose, acct);
                _packSoldOut = soldOut;
            }
            catch (Exception e)
            {
                if (_packScope.Count > 0)
                    Log.LogWarning("[ShopFix] 礼包作用域拉取失败，已清空放行集合: " + e.Message);
                ApplyPackScope(new HashSet<long>(), 0, 0, new Dictionary<long, long[]>());
            }
        }

        private void ApplyPackScope(HashSet<long> next, long sdOpen, long sdClose, Dictionary<long, long[]> acct)
        {
            _packScope = next;
            _sdOpen = sdOpen;
            _sdClose = sdClose;
            _packAcct = acct ?? new Dictionary<long, long[]>();
            var sb = new StringBuilder();
            foreach (var id in next) sb.Append(id).Append(',');
            var sig = sb.ToString();
            if (sig != _lastPackSig)
            {
                _lastPackSig = sig;
                Log.LogInfo("[ShopFix] 礼包作用域已更新(" + next.Count + ")：[" + sig.TrimEnd(',') + "]");
            }
        }

        // 额外文件日志仅供排查；高频 getter 不能在去重前同步打开文件写盘。
        private static bool _writeDetailedFileLog;
        private static bool _profileMonthlyEntry;
        private static long _lastWatchdogTicks;
        private static long _monthlyEntryStartedTicks;
        private static long _monthlyPrefixTicks;
        private static int _monthlyEntryFrame;
        private static int _monthlyEntryNumber;
        private static long _statusLookupTicks;
        private static long _statusLookupCalls;
        private static readonly string _subLogPath =
            @"C:\Users\Silent\Documents\seraph\logs\shopfix-sub.log";
        private static readonly object _subLogLock = new object();

        private static void SubFileLog(string what, string detail)
        {
            if (!_writeDetailedFileLog) return;
            try
            {
                lock (_subLogLock)
                    System.IO.File.AppendAllText(_subLogPath,
                        DateTime.Now.ToString("HH:mm:ss.fff") + " [" + what + "] " + detail + Environment.NewLine,
                        System.Text.Encoding.UTF8);
            }
            catch { }
        }

        private static void Note(string what, string detail)
        {
            var key = what + ":" + detail;
            lock (_logged)
            {
                if (!_logged.Add(key)) return;
            }
            SubFileLog(what, detail);
            Log.LogInfo("[ShopFix] " + what + " 放行 " + detail);
        }

        // 诊断专用：绕过 Note 的按 key 去重，保证每次都落盘（重复内容也记录）
        private static void NoteAlways(string what, string detail)
        {
            SubFileLog(what, detail);
            Log.LogInfo("[ShopFix] " + what + " " + detail);
        }

        private static void ReportMonthlyPerformance()
        {
            if (!_profileMonthlyEntry) return;
            var now = System.Diagnostics.Stopwatch.GetTimestamp();
            var lookupCalls = Interlocked.Exchange(ref _statusLookupCalls, 0);
            var lookupTicks = Interlocked.Exchange(ref _statusLookupTicks, 0);
            var frameMs = _lastWatchdogTicks == 0 ? 0
                : (now - _lastWatchdogTicks) * 1000.0 / System.Diagnostics.Stopwatch.Frequency;
            _lastWatchdogTicks = now;
            bool nextFrame = _monthlyEntryStartedTicks != 0 && UnityEngine.Time.frameCount > _monthlyEntryFrame;
            if (nextFrame || frameMs >= 250)
            {
                var entryMs = _monthlyEntryStartedTicks == 0 ? 0
                    : (now - _monthlyEntryStartedTicks) * 1000.0 / System.Diagnostics.Stopwatch.Frequency;
                var prefixMs = _monthlyPrefixTicks * 1000.0 / System.Diagnostics.Stopwatch.Frequency;
                var lookupMs = lookupTicks * 1000.0 / System.Diagnostics.Stopwatch.Frequency;
                Log.LogInfo($"[ShopFix] Monthly.perf {DateTime.Now:HH:mm:ss.fff} entry={_monthlyEntryNumber} frameMs={frameMs:0.00} prefixMs={prefixMs:0.00} entryToNextFrameMs={entryMs:0.00} lookups={lookupCalls} lookupMs={lookupMs:0.00}");
            }
            if (nextFrame) _monthlyEntryStartedTicks = 0;
        }

        private static long NowUnix() => ServerClockGate.TryUnix(out var now) ? now : DateTimeOffset.UtcNow.ToUnixTimeSeconds();

        // ---- 卡池闸门放行 ----

        // 放行条件：私服模式已注入 且（作用域内 或 调试全体模式）且服务器正在下发该池
        private static bool PoolUnblock(long id)
        {
            if (id == 0) return false;
            if (!_installed) return false;
            if (!_unblockAll && !_poolScope.ContainsKey(id)) return false;
            // 自定义窗口/强制开关即服务器 override 授权：客户端域 IsActive 按.master
            // 窗口自算排期（域刷新后过期池恒为 false），不能作为放行条件。
            // 窗口语义仍由 GetOpenAt/GetCloseAt 钳制生效：窗口外池照样不显示。
            return true;
        }

        private static IEnumerable<long> PoolCandidates()
        {
            if (!_unblockAll) return _poolScope.Keys;
            return FindAllIds(ActiveRepo());
        }

        private static List<long> FindAllIds(Lily.DomainActiveLotteryShopRepository actRepo)
        {
            var ids = new List<long>();
            try
            {
                if (actRepo == null) return ids;
                var raw = actRepo.FindAll();
                if (raw == null) return ids;
                int count = raw.Count;
                for (int i = 0; i < count; i++)
                {
                    try { ids.Add(raw[i]); } catch { }
                }
            }
            catch { }
            return ids;
        }

        private static long PoolIdOf(object instance)
        {
            try
            {
                return (instance as Lily.DomainLotteryShop)?.id ?? 0;
            }
            catch { return 0; }
        }

        private static bool PoolScopeWindow(long id, out long openAt, out long closeAt)
        {
            openAt = 0; closeAt = 0;
            if (!_poolScope.TryGetValue(id, out var info)) return false;
            if (info.HasWindow) { openAt = info.Open; closeAt = info.Close; }
            // An automatic pool without a custom window already carries its
            // live MasterRelease schedule in the game's timestamps. Leave
            // both getters untouched instead of applying the manual +30 day
            // display fallback.
            else if (_autoScopeIds.Contains(id)) return false;
            else { openAt = 0; closeAt = NowUnix() + 30L * 86400; }
            return true;
        }

        private static void TopCheckPlayablePostfix(ref bool __result)
        {
            if (!__result && EventGate.HasActiveWaveOverride())
                __result = true;
        }

        private static void PoolOpenedPostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = PoolIdOf(__instance);
            if (PoolUnblock(id)) { __result = true; Note("Pool.IsOpened", "id=" + id); }
        }

        private static void PoolExpiredPostfix(object __instance, ref bool __result)
        {
            if (!__result) return;
            var id = PoolIdOf(__instance);
            if (PoolUnblock(id)) { __result = false; Note("Pool.IsExpired", "id=" + id); }
        }

        private static void PoolDisplayedPostfix(object __instance, ref bool __result)
        {
            if (__result) return;
            var id = PoolIdOf(__instance);
            if (PoolUnblock(id)) { __result = true; Note("Pool.isDisplayed", "id=" + id); }
        }

        private static void PoolOpenAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = PoolIdOf(__instance);
                if (id == 0 || !PoolUnblock(id)) return;
                if (!PoolScopeWindow(id, out var open, out _)) return;
                if (__result > open) { __result = open; Note("Pool.GetOpenAt", "id=" + id); }
            }
            catch { }
        }

        private static void PoolCloseAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = PoolIdOf(__instance);
                if (id == 0 || !PoolUnblock(id)) return;
                if (!PoolScopeWindow(id, out _, out var close)) return;
                if (__result < close) { __result = close; Note("Pool.GetCloseAt", "id=" + id); }
            }
            catch { }
        }

        private static void LuaOpenedPostfix(string releaseLabel, ref bool __result)
        {
            if (ExchangeGate.TryReleaseOpen(releaseLabel, out var exchangeOpen))
            {
                __result = exchangeOpen;
                return;
            }
            if (__result || string.IsNullOrEmpty(releaseLabel)) return;
            try
            {
                if (PoolServedLabels().Contains(releaseLabel) || EventGate._forcedReleases.Contains(releaseLabel))
                {
                    __result = true;
                    Note("Lua.IsOpened", "label=" + releaseLabel);
                }
            }
            catch { }
        }

        // ---- GetActiveShopList 结果补入（仅作用域内的池） ----
        private static void ListPostfix0(object __result) { PatchPoolList(__result); }
        private static void ListPostfix1(object __result) { PatchPoolList(__result); }

        // 原逻辑判定：客户端域对该池的抽取上限判定（IsLimitDrawCount=true 即达限，
        // 与 IsOpened/IsExpired 同族的域内判定）。达限池按官方逻辑从卡池页隐藏。
        private static bool PoolLimitReached(object shopObj)
        {
            try
            {
                return (shopObj as Lily.DomainLotteryShop)?.IsLimitDrawCount ?? false;
            }
            catch { return false; }
        }

        // 原逻辑判定②：notHasItemThenHide 池在未持有任何票券时隐藏（官方行为）。
        // 票券列表来自域对象 GetTicketItemList()（List<DomainItem>），num=持有数。
        private static bool PoolTicketHidden(object shopObj)
        {
            try
            {
                var shop = shopObj as Lily.DomainLotteryShop;
                if (shop == null || !shop.notHasItemThenHide) return false;
                var list = shop.GetTicketItemList();
                if (list == null) return true;
                int n = list.Count;
                if (n == 0) return true;
                for (int i = 0; i < n; i++)
                {
                    var it = list[i];
                    if (it == null) continue;
                    if (it.num > 0) return false; // 持有任一票券
                }
                // 期限票补偿：GetTicketItemList 只统计普通票（consumeType=2），
                // 期限票池（consumeType=4，consumeTermStockItemId）会被误判"无票"。
                // 补查期限库存持有数（与原生 get_IsForceHide 的 GetTotalOwnedTermStockItemNum 同款判定）。
                try
                {
                    var lots = shop.GetLotteries();
                    if (lots != null)
                    {
                        int ln = lots.Count;
                        for (int i = 0; i < ln; i++)
                        {
                            var lt = lots[i];
                            if (lt == null) continue;
                            long tsid = lt.consumeTermStockItemId;
                            if (tsid <= 0) continue;
                            int owned = Lily.Domain.termStockItem.GetTotalOwnedTermStockItemNum(tsid);
                            if (owned > 0) return false; // 持有有效期限票
                        }
                    }
                }
                catch { /* 期限库存查询失败按原逻辑处理 */ }
                return true; // 一张票都没有
            }
            catch { return false; }
        }

        private static void PatchPoolList(object list)
        {
            if (list is not Il2CppSystem.Collections.Generic.List<Lily.DomainLotteryShop> shops) return;
            if (!_installed) return;
            if (_poolScope.Count == 0 && !_unblockAll) return;
            try
            {
                var existing = new HashSet<long>();
                int n = shops.Count;
                for (int i = 0; i < n; i++)
                {
                    var id = PoolIdOf(shops[i]);
                    if (id != 0) existing.Add(id);
                }

                var shopRepo = ShopRepo();
                if (shopRepo == null) return;
                foreach (var id in PoolCandidates())
                {
                    if (existing.Contains(id)) continue;
                    // 自动作用域：达限池按原逻辑（客户端域 IsLimitDrawCount）隐藏，不复活；
                    // 手动 override 强开的池不受此限。
                    if (_autoScopeIds.Contains(id))
                    {
                        var probe = shopRepo.GetOrNull(id);
                        if (probe == null) continue;
                        // 自动作用域按原逻辑过滤：达限 / 无票 的池不复活（官方行为即隐藏）。
                        string hideReason = null;
                        if (PoolLimitReached(probe)) hideReason = "达限";
                        else if (PoolTicketHidden(probe)) hideReason = "无票";
                        if (hideReason != null)
                        {
                            Note("Pool.原逻辑隐藏", "id=" + id + " (" + hideReason + ")");
                            continue;
                        }
                        // probe 复用为补入对象，避免二次 GetOrNull
                        try { shops.Add(probe); } catch { continue; }
                        existing.Add(id);
                        Note("Pool.补入列表", "id=" + id);
                        continue;
                    }
                    // 作用域内即服务器授权，客户端域 IsActive 不再作为补入条件。
                    var shopObj = shopRepo.GetOrNull(id);
                    if (shopObj == null) continue;
                    try { shops.Add(shopObj); } catch { continue; }
                    existing.Add(id);
                    Note("Pool.补入列表", "id=" + id);
                }
            }
            catch { }
        }

        private static Lily.DomainActiveLotteryShopRepository ActiveRepo()
        {
            try
            {
                return Lily.Domain.activeLotteryShop;
            }
            catch { return null; }
        }

        private static Lily.DomainLotteryShopRepository ShopRepo()
        {
            try
            {
                return Lily.Domain.lotteryShop;
            }
            catch { return null; }
        }

        // 作用域内池的 releaseLabel 集合（供 Lua 全局闸门比对）
        private static HashSet<string> PoolServedLabels()
        {
            var scope = _poolScope;
            if (scope.Count == 0 && !_unblockAll) return _noPoolLabels;

            var now = DateTime.UtcNow;
            var cache = _poolLabelCache;
            bool current = cache != null && ReferenceEquals(cache.Scope, scope);
            if (current && cache.IsFresh(now))
                return cache.Labels;
            if (_buildingLabels) return current ? cache.Labels : _noPoolLabels;

            var set = new HashSet<string>();
            _buildingLabels = true;
            try
            {
                var shopRepo = ShopRepo();
                var activeRepo = ActiveRepo();
                if (shopRepo != null && activeRepo != null)
                {
                    IEnumerable<long> candidates = _unblockAll ? FindAllIds(activeRepo) : scope.Keys;
                    foreach (var id in candidates)
                    {
                        try
                        {
                            if (!activeRepo.IsActive(id)) continue;
                            var shopObj = shopRepo.GetOrNull(id);
                            if (shopObj == null) continue;
                            var lbl = shopObj.master?.ReleaseLabel;
                            if (!string.IsNullOrEmpty(lbl)) set.Add(lbl);
                        }
                        catch { }
                    }
                }
            }
            catch { }
            finally
            {
                // A refresh during construction cannot make labels from an old scope reusable.
                _poolLabelCache = new PoolLabelCache(scope, set, now);
                _buildingLabels = false;
            }
            return set;
        }

        // ---- 礼包闸门放行 ----

        // 每次读取当前域对象；仅在 startdash 回退窗口需要时读取 Label。
        private static long PackMasterId(object instance, out int type, out FlatbufferNative.MasterGamelibProduct master)
        {
            type = -1; master = null;
            try
            {
                var product = instance as Lily.DomainGamelibProduct;
                if (product == null) return 0;
                master = product.master;
                if (master == null) return 0;
                type = (int)master.Type;
                return master.Id;
            }
            catch { return 0; }
        }

        // 作用域内 type=Pack 的商品一律放行（服务器 /api/admin/shop-packs 已按
        // 官服 MasterRelease 窗口筛过；本地 master 快照的窗口是过期的静态值，
        // 注册期 IsValidTerm(Product) 会用快照误拦）。startdash 系额外享受
        // 建号→+7 天的真实窗口（快照完全表达不了该窗口）。
        // 章节触发包（isTriggerSales）不在作用域时走客户端原生逻辑（通关
        // 触发 + triggeredAt 时限窗）；被管理端强开/设窗/账号窗覆盖时由
        // 服务器加入作用域，此处照常放行。
        private static bool PackAllow(long id, int type)
        {
            return _installed && type == 1 && id != 0 && _packScope.Contains(id);
        }

        private static bool PackIsStartDash(string label)
        {
            return !string.IsNullOrEmpty(label)
                && label.IndexOf("startdash", StringComparison.OrdinalIgnoreCase) >= 0;
        }

        private static void PackValidTermPostfix(object __instance, ref bool __result)
        {
            var id = PackMasterId(__instance, out var type, out _);
            if (_packSoldOut.Contains(id)) { if (__result) __result = false; return; }
            if (__result) return;
            if (PackAllow(id, type)) { __result = true; Note("Pack.IsValidTerm", "id=" + id); }
        }

        private static void PackPurchasablePostfix(object __instance, ref bool __result)
        {
            var id = PackMasterId(__instance, out var type, out _);
            if (_packSoldOut.Contains(id)) { if (__result) { __result = false; Note("Pack.IsPurchasable", "id=" + id + " (售罄拒购)"); } return; }
            if (__result) return;
            if (PackAllow(id, type)) { __result = true; Note("Pack.IsPurchasable", "id=" + id); }
        }

        private static void PackOpenAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = PackMasterId(__instance, out var type, out var master);
                if (!PackAllow(id, type) || __result <= 0) return;
                if (_packAcct.TryGetValue(id, out var w) && w[0] > 0 && __result > w[0])
                {
                    __result = w[0];
                    Note("Pack.GetOpenAt", "id=" + id + " (账号窗口)");
                    return;
                }
                var open = PackIsStartDash(master.Label) ? _sdOpen : 0;
                if (open != 0 && __result > open) { __result = open; Note("Pack.GetOpenAt", "id=" + id); }
            }
            catch { }
        }

        private static void PackCloseAtPostfix(object __instance, ref long __result)
        {
            try
            {
                var id = PackMasterId(__instance, out var type, out _);
                if (!PackAllow(id, type)) return;
                // 只在有真实窗口（账号窗口 / 覆盖窗口 / master 日期窗）时校正；
                // 无窗口的强开包保持 master 原值，倒计时横幅由 isRemainingTimeHidden 隐藏。
                if (_packAcct.TryGetValue(id, out var w) && w[1] > 0 && __result < w[1])
                {
                    __result = w[1];
                    Note("Pack.GetCloseAt", "id=" + id + " (真实窗口)");
                }
            }
            catch { }
        }

        // 倒计时横幅可见性：作用域内且有真实窗口 → 强制显示（走 GetCloseAt 倒计时路径）；
        // 作用域内但无任何窗口 → 强制隐藏（不显示假的 30 天/终了文本）。
        private static void PackHiddenPostfix(object __instance, ref bool __result)
        {
            try
            {
                var id = PackMasterId(__instance, out var type, out _);
                if (!PackAllow(id, type)) return;
                if (_packAcct.TryGetValue(id, out var w) && w[1] > 0)
                {
                    if (__result) { __result = false; Note("Pack.isRemainingTimeHidden", "id=" + id + " 显示倒计时"); }
                }
                else if (!__result)
                {
                    __result = true;
                    Note("Pack.isRemainingTimeHidden", "id=" + id + " 无窗口隐藏横幅");
                }
            }
            catch { }
        }

        // 期间区间文本（販売期間）：有真实窗口的作用域包返回空，逼 UI 走
        // GetCloseAt 倒计时路径（反汇编：CreatePackProductEntity 先查该文本，
        // 非空则不渲染倒计时横幅）。
        private static void PackTermStringPostfix(object __instance, ref string __result)
        {
            try
            {
                var id = PackMasterId(__instance, out var type, out _);
                if (!PackAllow(id, type)) return;
                if (_packAcct.TryGetValue(id, out var w) && w[1] > 0 && !string.IsNullOrEmpty(__result))
                {
                    __result = "";
                    Note("Pack.GetTermString", "id=" + id + " 清空区间文本改用倒计时");
                }
            }
            catch { }
        }

        // Repository.IsValidTerm(Product)：借 GetOrNull(Product) 还原域对象再判定
        private static void PackRepoValidTermPostfix(object __instance, object product, ref bool __result)
        {
            if (__result || !_installed) return;
            try
            {
                if (__instance is not Lily.DomainGamelibProductRepository repo || product is not GreeGameLib.Product item) return;
                var dom = repo.GetOrNull(item);
                if (dom == null) return;
                var id = PackMasterId(dom, out var type, out _);
                if (PackAllow(id, type)) { __result = true; Note("Pack.Repo.IsValidTerm", "id=" + id); }
            }
            catch { }
        }

        // ---- 支付链 hook 实现：queryOrder 前缀结算 + 其余假成功 ----

        // __0=Product __1=onSuccess(Action<Order>) __2=onFailure __3=onSuccessNeedCaution
        private static bool PayQueryOrderPrefix(object[] __args)
        {
            try
            {
                var product = __args != null && __args.Length > 0 ? __args[0] : null;
                var onSuccess = __args != null && __args.Length > 1 ? __args[1] : null;
                var onFailure = __args != null && __args.Length > 2 ? __args[2] : null;
                var pidStr = product?.GetType().GetMethod("getProductId")?.Invoke(product, null) as string;
                Note("Pay.queryOrder", "triggered pid=" + pidStr);
                // 订阅（月費方案）：productId 为字符串（com.heavenburnsred.subscription.*）。
                // 原生契约确认后走到这里 —— 结算交 lilypad（写 user_subscription_second +
                // 加入奖励入礼物盒），构造假 Order 走原生購入完了状态机。
                if (!string.IsNullOrEmpty(pidStr)
                    && (pidStr.StartsWith("com.heavenburnsred.subscription", StringComparison.Ordinal)
                        || string.Equals(pidStr, _nativeSubscriptionProductId, StringComparison.Ordinal)))
                {
                    var masterProductId = SubscriptionMasterProductId(pidStr);
                    if (_http != null && !string.IsNullOrEmpty(masterProductId)
                        && !string.IsNullOrEmpty(_subConfirmRequestUrl) && !string.IsNullOrEmpty(_subConfirmStatusUrl)
                        && StartServerConfirm(masterProductId, pidStr, product, onSuccess, onFailure,
                            _subConfirmRequestUrl, _subConfirmStatusUrl))
                        return false;
                    InvokeCallback(onFailure, 0, "subscription confirmation unavailable (server)");
                    return false;
                }
                if (string.IsNullOrEmpty(_purchaseUrl) || !long.TryParse(pidStr, out var pid))
                {
                    Note("Pay.queryOrder", "FAILED: url empty or bad pid=" + pidStr);
                    InvokeCallback(onFailure, 0, "purchase unavailable (plugin config)");
                    return false;
                }
                // v2.6.0：确认页改到游戏外部——优先请求 lilypad 拉起浏览器确认页，
                // 后台线程轮询确认结果，玩家确认后才本地结算并继续状态机；取消/超时
                // 走 onFailure（HcShopPurchaseState 自带失败处理回商店）。
                if (StartServerConfirm(pid, product, onSuccess, onFailure))
                    return false; // 挂起等待服务端确认结果，结算延迟到结果回调
                // v2.5.0 兜底：服务端确认不可用（HTTP 失败/未配置）时弹游戏原生
                // DialogUtil 确认框；再失败退回原同步结算路径，保证购买链可用性
                if (ShowPurchaseConfirm(pid, product, onSuccess, onFailure))
                    return false;
                var (ok, body) = PostPurchase(pid);
                if (!ok)
                {
                    // 结算失败（限购/未知产品等）：把服务器错误透传给失败弹窗
                    Note("Pay.queryOrder", "FAILED http: " + body);
                    InvokeCallback(onFailure, 0, ShortMsg(body));
                    return false;
                }
                InvokeCallback(onSuccess, MakeOrder(pid, "local-" + DateTime.UtcNow.Ticks));
                Note("Pay.queryOrder", "settled pid=" + pid);
            }
            catch (Exception e)
            {
                Log.LogWarning("[ShopFix] Pay.queryOrder: " + e);
                try { InvokeCallback(__args != null && __args.Length > 2 ? __args[2] : null, 0, "purchase hook error"); } catch { }
            }
            return false; // 跳过 native 网关
        }

        // ---- v2.5.0 本地服务端商品购买确认页 ----
        private static long _confirmPid;
        private static object _confirmOnSuccess, _confirmOnFailure;
        private static Il2CppSystem.Action _confirmOkAct, _confirmCancelAct; // 静态持有防 GC

        // ---- v2.6.0 服务端外部购买确认 ----
        // 主线程派发队列：轮询线程把「回调派发」闭包入队，PayLateUpdatePrefix
        // （主线程每帧）消费——本环境 SynchronizationContext 为 null（实证），
        // 队列+帧末 hook 是无依赖的可靠主线程调度。
        private static readonly ConcurrentQueue<Action> _mainQueue = new ConcurrentQueue<Action>();
        private static int _srvConfirmPending;

        // 弹游戏原生确认对话框（DialogUtil.Show，确认/取消双钮）。
        // 返回 false = 弹窗未成（无 UIDialog 实例/反射失败），调用方退回同步结算。
        private static bool ShowPurchaseConfirm(long pid, object product, object onSuccess, object onFailure)
        {
            if (_confirmPid != 0) return true; // 已有确认页挂起，不重复结算也不重复弹
            try
            {
                var info = FetchPackConfirmInfo(pid, product);
                var dlgType = MetadataCache.TypeByName("Lily.UIDialog") ?? MetadataCache.TypeByName("UIDialog");
                if (dlgType == null) { Note("ConfirmPage", "UIDialog type not found"); return false; }
                // 取可用 UIDialog 实例：游戏对话框是持久 UI 对象，场景中找现成实例。
                // FindObjectsOfTypeAll 返回基类 Object 代理，必须 TryCast 到 UIDialog
                // （v2.6.0 直接把 Object 塞给 Show 反射调用 → ArgumentException 实证）
                object dialog = null;
                var all = UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(dlgType));
                // 编译期无 Lily.UIDialog 代理（v2.6.1 实证 CS0234）——反射构造泛型 TryCast
                var tryCastMi = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                foreach (var o in all)
                {
                    if (!(o is Il2CppObjectBase iob)) continue;
                    var d = tryCastMi?.MakeGenericMethod(dlgType).Invoke(iob, null);
                    if (d != null) { dialog = d; break; }
                }
                if (dialog == null) { Note("ConfirmPage", "no UIDialog instance in scene"); return false; }
                var util = MetadataCache.TypeByName("Lily.DialogUtil") ?? MetadataCache.TypeByName("DialogUtil");
                if (util == null) { Note("ConfirmPage", "DialogUtil not found"); return false; }
                MethodInfo show = null;
                foreach (var m in AccessTools.GetDeclaredMethods(util))
                    if (m != null && m.Name == "Show" && m.GetParameters().Length == 12) { show = m; break; }
                if (show == null) { Note("ConfirmPage", "DialogUtil.Show(12) not found"); return false; }
                var ps = show.GetParameters();
                _confirmPid = pid;
                _confirmOnSuccess = onSuccess;
                _confirmOnFailure = onFailure;
                _confirmOkAct = DelegateSupport.ConvertDelegate<Il2CppSystem.Action>(
                    (Action)ConfirmPurchaseOk);
                _confirmCancelAct = DelegateSupport.ConvertDelegate<Il2CppSystem.Action>(
                    (Action)ConfirmPurchaseCancel);
                var args = new object[ps.Length];
                args[0] = dialog;
                args[1] = info;
                for (var i = 2; i < ps.Length; i++)
                {
                    var pt = ps[i].ParameterType;
                    if (i == 3) args[i] = _confirmOkAct;        // okCallback
                    else if (i == 4) args[i] = _confirmCancelAct; // cancelCallback
                    else if (i == 7) args[i] = "購入する";        // okButtonText
                    else if (i == 8) args[i] = "キャンセル";      // cancelButtonText
                    else if (pt == typeof(bool)) args[i] = i == 10 || i == 11 ? (object)true : (object)true;
                    else if (pt.IsEnum) args[i] = Enum.ToObject(pt, 0);
                    else if (pt == typeof(string)) args[i] = i == 6 ? (object)"SY_Ok" : (object)"SY_Menu_Open";
                    else args[i] = ps[i].HasDefaultValue ? ps[i].DefaultValue : null;
                }
                show.Invoke(null, args);
                Note("ConfirmPage", "shown pid=" + pid);
                return true;
            }
            catch (Exception e)
            {
                Log.LogWarning("[ShopFix] ConfirmPage: " + e.GetType().Name + ": " + e.Message
                    + (e.InnerException != null ? " | inner: " + e.InnerException.GetType().Name + ": " + e.InnerException.Message : ""));
                _confirmPid = 0;
                return false;
            }
        }

        // 确认页正文：lilypad shop-packs 的 name/limitedCount/purchased + Product 价格
        private static string FetchPackConfirmInfo(long pid, object product)
        {
            string name = null, counts = null;
            try
            {
                var json = _http.GetStringAsync(_packUrl).GetAwaiter().GetResult();
                using var doc = JsonDocument.Parse(json);
                foreach (var p in doc.RootElement.GetProperty("packs").EnumerateArray())
                {
                    if (p.TryGetProperty("productId", out var idEl) && idEl.GetString() == pid.ToString())
                    {
                        name = p.TryGetProperty("name", out var n) ? n.GetString() : null;
                        var lim = p.TryGetProperty("limitedCount", out var lc) ? lc.GetInt64() : 0;
                        var pur = p.TryGetProperty("purchased", out var pu) ? pu.GetInt64() : 0;
                        counts = lim > 0 ? $"购买次数: {pur}/{lim}" : $"已购次数: {pur}";
                        break;
                    }
                }
            }
            catch (Exception e) { Note("ConfirmPage", "pack info: " + e.Message); }
            string price = null;
            try
            {
                foreach (var getter in new[] { "getFormattedPrice", "getFormatted_price", "getPrice" })
                {
                    var v = product?.GetType().GetMethod(getter)?.Invoke(product, null);
                    if (v != null) { price = v.ToString(); break; }
                }
            }
            catch { }
            var sb = new StringBuilder();
            if (!string.IsNullOrEmpty(name)) sb.AppendLine(name);
            sb.AppendLine("商品ID: " + pid);
            if (!string.IsNullOrEmpty(counts)) sb.AppendLine(counts);
            if (!string.IsNullOrEmpty(price)) sb.AppendLine("価格: " + price);
            sb.AppendLine();
            sb.AppendLine("上記内容で購入しますか？");
            return sb.ToString();
        }

        // 确认 → 本地结算 → 继续状态机（onSuccess → submit → 完成态）
        private static void ConfirmPurchaseOk()
        {
            var pid = _confirmPid;
            var onSuccess = _confirmOnSuccess;
            var onFailure = _confirmOnFailure;
            ClearConfirm();
            Note("ConfirmPage", "ok pid=" + pid);
            try
            {
                var (ok, body) = PostPurchase(pid);
                if (ok)
                    InvokeCallback(onSuccess, MakeOrder(pid, "local-" + DateTime.UtcNow.Ticks));
                else
                {
                    Note("ConfirmPage", "settle FAILED: " + body);
                    InvokeCallback(onFailure, 0, ShortMsg(body));
                }
            }
            catch (Exception e)
            {
                Log.LogWarning("[ShopFix] ConfirmOk: " + e.Message);
                InvokeCallback(onFailure, 0, "settlement error");
            }
        }

        // 取消 → 走 onFailure（游戏自带失败处理回商店，不结算不扣次数）
        private static void ConfirmPurchaseCancel()
        {
            var onFailure = _confirmOnFailure;
            var pid = _confirmPid;
            ClearConfirm();
            Note("ConfirmPage", "cancelled pid=" + pid);
            InvokeCallback(onFailure, 0, "購入をキャンセルしました");
        }

        private static void ClearConfirm()
        {
            _confirmPid = 0;
            _confirmOnSuccess = null;
            _confirmOnFailure = null;
            _confirmOkAct = null;
            _confirmCancelAct = null;
        }

        // ---- v2.6.0 服务端外部购买确认 ----
        // 请求 lilypad 拉起浏览器确认页（POST confirm-request），后台线程轮询
        // confirm-status；拿到决定后经主线程 SynchronizationContext 派发 il2cpp
        // 回调（interop 主线程约束）。返回 false = 服务端确认不可用，调用方退回
        // 游戏内对话框兜底。确认 → 结算+onSuccess；取消/超时 → onFailure。
        private static bool StartServerConfirm(long pid, object product, object onSuccess, object onFailure)
        {
            return StartServerConfirm(pid.ToString(), pid.ToString(), product, onSuccess, onFailure,
                _packUrl + "/confirm-request", _packUrl + "/confirm-status");
        }

        private static bool StartServerConfirm(string serverProductId, string orderProductId, object product,
            object onSuccess, object onFailure, string requestUrl, string statusUrl)
        {
            if (Interlocked.CompareExchange(ref _srvConfirmPending, 1, 0) != 0)
            {
                InvokeCallback(onFailure, 0, "another purchase confirmation is pending");
                return true;
            }
            if (_http == null) { Interlocked.Exchange(ref _srvConfirmPending, 0); Note("ConfirmSrv", "skipped: http null"); return false; }
            try
            {
                // v2.7.1：把游戏 Product 自带的名称/价格/有償石传给服务端确认页
                // （master 行没有价格字段，游戏 wire 数据才是玩家看到的真实值）
                var payload = new Dictionary<string, string> { ["productId"] = serverProductId };
                try
                {
                    foreach (var pair in new[] {
                        new[] { "getName", "name" }, new[] { "getPriceString", "price" },
                        new[] { "getCharge", "charge" }, new[] { "getDescription", "description" } })
                    {
                        var v = product?.GetType().GetMethod(pair[0])?.Invoke(product, null) as string;
                        if (!string.IsNullOrEmpty(v)) payload[pair[1]] = v;
                    }
                    Note("ConfirmSrv", "product fields: name=" + (payload.ContainsKey("name") ? payload["name"] : "<empty>")
                        + " price=" + (payload.ContainsKey("price") ? payload["price"] : "<empty>")
                        + " charge=" + (payload.ContainsKey("charge") ? payload["charge"] : "<empty>")
                        + " type=" + (product?.GetType().Name ?? "<null>"));
                }
                catch (Exception ex)
                {
                    Note("ConfirmSrv", "product fields FAILED: " + ex.GetType().Name + ": " + ex.Message
                        + (ex.InnerException != null ? " | " + ex.InnerException.Message : ""));
                }
                using var req = new HttpRequestMessage(HttpMethod.Post, requestUrl)
                {
                    Content = new StringContent(System.Text.Json.JsonSerializer.Serialize(payload), Encoding.UTF8, "application/json"),
                };
                var resp = _http.SendAsync(req).GetAwaiter().GetResult();
                var body = resp.Content.ReadAsStringAsync().GetAwaiter().GetResult();
                if (!resp.IsSuccessStatusCode)
                {
                    Interlocked.Exchange(ref _srvConfirmPending, 0);
                    Note("ConfirmSrv", "request HTTP " + (int)resp.StatusCode);
                    return false;
                }
                string token = null;
                using (var doc = JsonDocument.Parse(body))
                    if (doc.RootElement.TryGetProperty("token", out var t)) token = t.GetString();
                if (string.IsNullOrEmpty(token))
                {
                    Interlocked.Exchange(ref _srvConfirmPending, 0);
                    Note("ConfirmSrv", "no token in response");
                    return false;
                }
                Note("ConfirmSrv", "requested pid=" + serverProductId);
                var poll = new Thread(() =>
                {
                    string decision = null;
                    var settled = false;
                    string settleErr = null;
                    for (var i = 0; i < 180; i++) // 最长等 3 分钟
                    {
                        Thread.Sleep(1000);
                        try
                        {
                            var s = _http.GetStringAsync(statusUrl + "?token=" + Uri.EscapeDataString(token)).GetAwaiter().GetResult();
                            using var sdoc = JsonDocument.Parse(s);
                            var root = sdoc.RootElement;
                            if (root.TryGetProperty("decided", out var d) && d.GetBoolean())
                            {
                                decision = root.TryGetProperty("decision", out var dc) ? dc.GetString() : null;
                                // v2.7.3：decide=ok 时服务端已同步结算——取真实结算结果
                                if (root.TryGetProperty("settled", out var st)) settled = st.GetBoolean();
                                if (root.TryGetProperty("settleError", out var se) && se.ValueKind == JsonValueKind.String)
                                    settleErr = se.GetString();
                                break;
                            }
                        }
                        catch (Exception e) { Note("ConfirmSrv", "poll: " + e.Message); }
                    }
                    _mainQueue.Enqueue(() =>
                    {
                        Interlocked.Exchange(ref _srvConfirmPending, 0);
                        Note("ConfirmSrv", "decision=" + (decision ?? "timeout") + " settled=" + settled + " pid=" + serverProductId);
                        if (decision == "ok")
                        {
                            if (settled)
                            {
                                // 服务端已在 decide=ok 时结算入账——这里只派发状态机回调
                                var purchaseId = "local-" + DateTime.UtcNow.Ticks;
                                var order = long.TryParse(orderProductId, out var numericOrderProductId)
                                    ? MakeOrder(numericOrderProductId, purchaseId)
                                    : MakeOrderStr(orderProductId, purchaseId);
                                InvokeCallback(onSuccess, order);
                            }
                            else
                            {
                                // 结算失败（限购拒单等）：走 onFailure（游戏错误框回商店）
                                Note("ConfirmSrv", "settle FAILED: " + settleErr);
                                InvokeCallback(onFailure, 0, ShortMsg(settleErr ?? "settlement failed"));
                            }
                        }
                        else
                        {
                            InvokeCallback(onFailure, 0, decision == null ? "確認がタイムアウトしました" : "購入をキャンセルしました");
                        }
                    });
                });
                poll.IsBackground = true;
                poll.Start();
                return true;
            }
            catch (Exception e)
            {
                Log.LogWarning("[ShopFix] ServerConfirm: " + e.GetType().Name + ": " + e.Message);
                Interlocked.Exchange(ref _srvConfirmPending, 0);
                return false;
            }
        }

        // __0=Order __1=onSuccess(Action) __2=onFailure —— 结算已在 queryOrder 完成
        private static bool PaySubmitPrefix(object[] __args)
        {
            Note("Pay.submit", "triggered");
            try { InvokeCallback(__args != null && __args.Length > 1 ? __args[1] : null); } catch { }
            return false;
        }

        // __0=purchaseId __1=onSuccess(Action<Order>) —— 轮询直接返回已购状态
        private static bool PayQuerySubmittedPrefix(object[] __args)
        {
            Note("Pay.querySubmitted", "triggered");
            try { InvokeCallback(__args != null && __args.Length > 1 ? __args[1] : null, MakeOrder(0, "local-poll")); } catch { }
            return false;
        }

        // __0=onSuccess(Action<bool>) __1=onFailure —— 恢复/确认检查直接通过
        private static bool PayConfirmPrefix(object[] __args)
        {
            Note("Pay.confirm", "triggered");
            try { InvokeCallback(__args != null && __args.Length > 0 ? __args[0] : null, true); } catch { }
            return false;
        }

        // queryPurchaseAlert 全重载通用短路：自适应识别 Product/onSuccess/onFailure。
        // v2.7.0：警告查询**不再结算**——旧版在 alert 阶段就 PostPurchase，确认页
        // 取消/失败时早已入账扣次数（用户实测）；现在入账只发生在确认页 OK 之后
        // 的 queryOrder 结算点。此处只回无警告应答（金额 0 → underLimit 继续）。
        private static bool PayQueryAlertPrefix(object[] __args)
        {
            try
            {
                object product = null, onSuccess = null;
                foreach (var a in __args ?? Array.Empty<object>())
                {
                    if (a == null) continue;
                    var t = a.GetType();
                    if (product == null && AccessTools.Method(t, "getProductId") != null) product = a;
                    else if (onSuccess == null && (a is Delegate || !DescribeIl2CppDelegate(a).StartsWith("<")))
                        onSuccess = a;
                }
                var pidStr = product?.GetType().GetMethod("getProductId")?.Invoke(product, null) as string;
                Note("Pay.queryAlert", "triggered pid=" + pidStr + " onSuccess=" + DescribeIl2CppDelegate(onSuccess));
                InvokeCallback(onSuccess, MakeJsonObject("GreeGameLib.PurchaseAlert",
                    "{\"purchaseAlert\":false,\"displayAlert\":false,\"alertPurchase\":false,\"display_alert\":false,\"alert_purchase\":false," +
                    "\"totalAmount\":0,\"thresholdAmount\":0,\"total_amount\":0,\"threshold_amount\":0,\"price\":0,\"needCaution\":false}"));
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] Pay.queryAlert: " + e); }
            return false;
        }

        // 下一帧重试转移：OnStateBegin 栈退出后状态机不再 busy
        private static System.Collections.IEnumerator DelayedTransition()
        {
            yield return null;
            if (!TransitionPurchaseComplete())
            {
                yield return null;
                TransitionPurchaseComplete();
            }
        }

        // 帧末转移标志：OnStateBegin 栈内 Transition 被 Arbor 拒绝，
        // 在 HcShopPurchaseState.OnStateLateUpdate（Arbor 的帧末回调）里重试。
        private static bool _deferTransition;

        // 帧末转移 hook：不短路，仅消费标志后照常执行原回调
        private static void PayLateUpdatePrefix(object __instance)
        {
            // v2.6.2：消费主线程派发队列——外部确认轮询线程把回调派发闭包入队，
            // 此处（主线程每帧）依次执行（本环境 SynchronizationContext 为 null）
            while (_mainQueue.TryDequeue(out var act))
            {
                try { act(); } catch (Exception e) { Log.LogWarning("[ShopFix] mainQueue: " + e.Message); }
            }
            // v2.3.1 强制转移：FSM.now 实证直调成功后状态机活跃在 HcShopPurchaseExperienceState
            // 但不离开（b__14_1 无异常也无效果，疑似其内部 Transition 未生效）。从当前活跃态
            // 帧末调用 Arbor.StateBehaviour.Transition(StateLink)——合法转移（状态就是当前态）。
            try
            {
                var tn2 = __instance?.GetType().Name ?? "";
                if (_forceMajorTransition && tn2 == "HcShopPurchaseExperienceState")
                {
                    _forceMajorTransition = false;
                    // v2.3.2：interop 代理上字段可能变属性/改名——字段+属性全层级模糊检索
                    object link = null;
                    var t = __instance.GetType();
                    for (var ct = t; ct != null && link == null; ct = ct.BaseType)
                    {
                        foreach (var f in ct.GetFields(BF | BindingFlags.Public | BindingFlags.Instance))
                            if (f != null && f.Name.IndexOf("registeredMajorStateLink", StringComparison.OrdinalIgnoreCase) >= 0)
                            { link = f.GetValue(__instance); break; }
                        if (link == null)
                            foreach (var p in ct.GetProperties(BF | BindingFlags.Public | BindingFlags.Instance))
                                if (p != null && p.Name.IndexOf("registeredMajorStateLink", StringComparison.OrdinalIgnoreCase) >= 0)
                                { link = p.GetValue(__instance); break; }
                    }
                    if (link == null)
                    {
                        // 诊断：列出该代理上所有含 StateLink 的成员名
                        var names = new List<string>();
                        for (var ct = t; ct != null; ct = ct.BaseType)
                        {
                            foreach (var f in ct.GetFields(BF | BindingFlags.Public | BindingFlags.Instance))
                                if (f != null && f.Name.Contains("StateLink")) names.Add("F:" + f.Name);
                            foreach (var p in ct.GetProperties(BF | BindingFlags.Public | BindingFlags.Instance))
                                if (p != null && p.Name.Contains("StateLink")) names.Add("P:" + p.Name);
                        }
                        Note("FSM.force", "registeredMajorStateLink not found; StateLink members=["
                            + string.Join(",", names) + "]");
                    }
                    else
                    {
                        MethodInfo trans = null;
                        foreach (var m in __instance.GetType().GetMethods(BF | BindingFlags.Public | BindingFlags.Instance))
                            if (m != null && m.Name == "Transition" && m.GetParameters().Length == 1
                                && m.GetParameters()[0].ParameterType.Name.Contains("StateLink"))
                            { trans = m; break; }
                        if (trans == null)
                        {
                            Note("FSM.force", "Transition(StateLink) not found");
                        }
                        else
                        {
                            var r = trans.Invoke(__instance, new[] { link });
                            Note("FSM.force", "Transition(registeredMajorStateLink) -> " + (r?.ToString() ?? "<void>"));
                        }
                    }
                }
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] FSM.force: " + e.Message); _forceMajorTransition = false; }
            if (!_deferTransition) return;
            _deferTransition = false;
            TransitionPurchaseComplete();
        }

        private static bool _forceMajorTransition;

        // 在活跃的 HcShopPurchaseState 上触发 completePurchaseStateLink 状态转移。
        // 强类型 interop 访问：非泛型 FindObjectsOfTypeAll 的元素是基类代理、
        // 字段反射名不可靠，全部走 TryCast + 直接字段/方法访问。
        private static bool TransitionPurchaseComplete()
        {
            try
            {
                var states = UnityEngine.Object.FindObjectsOfTypeAll(
                    Il2CppInterop.Runtime.Il2CppType.Of<OniHcShop.HcShopPurchaseState>());
                Note("PayTransition", "found " + states.Length);
                foreach (var o in states)
                {
                    var st = o.TryCast<OniHcShop.HcShopPurchaseState>();
                    if (st == null) continue;
                    var go = st.gameObject;
                    if (go == null || !go.activeInHierarchy)
                    { Note("PayTransition", "skip inactive " + st.GetInstanceID()); continue; }
                    var link = st.completePurchaseStateLink;
                    if (link == null) { Note("PayTransition", "link null, skip"); continue; }
                    // OnStateBegin 执行栈内转移需要 immediate，否则被状态机拒绝
                    var r = st.Transition(link, true);
                    Note("PayTransition", "Transition(immediate) on #" + st.GetInstanceID() + " -> " + r);
                    if (r) return true;
                    r = st.Transition(link);
                    Note("PayTransition", "Transition(plain) -> " + r);
                    if (r) return true;
                }
                Note("PayTransition", "no transition succeeded");
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] PayTransition: " + e); }
            return false;
        }

        // __0=onSuccess(Action<PurchaseAlertSetting>) __1=onFailure
        private static bool PayQueryAlertSettingPrefix(object[] __args)
        {
            Note("Pay.queryAlertSetting", "triggered");
            try
            {
                var onSuccess = __args != null && __args.Length > 0 ? __args[0] : null;
                InvokeCallback(onSuccess, MakeJsonObject("GreeGameLib.PurchaseAlertSetting",
                    "{\"alert_purchase\":false,\"threshold_amount\":0}"));
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] Pay.queryAlertSetting: " + e.Message); }
            return false;
        }

        private static object MakeJsonObject(string typeName, string json)
        {
            var t = MetadataCache.TypeByName(typeName);
            if (t == null) throw new InvalidOperationException(typeName + " not found");
            var ctor = AccessTools.Constructor(t, new[] { typeof(string) });
            if (ctor == null) throw new InvalidOperationException(typeName + " has no json ctor");
            return ctor.Invoke(new object[] { json });
        }

        // GGLReceiver.doCallback(string json, string type)——native 结果回调进 C# UI
        // 的必经之路。native 網関直連原域名不可達，支付链上的 FAILED（code=1000
        // Network Error）在这里改写成合法成功值，其余全部交给游戏自己的 Arbor 状态机。
        //
        // v2.2 根因定论（反汇编实证，推翻 v2.0~v2.1.1「手动顶完成界面 + 换掉 transitionOk」）：
        //   HcShopAgeConfirmationState.OnStateBegin(0x426D980) → Payment.verifyAge，
        //   成功回调 <VerifyAge>b__8_0(0x426DA60) 按 AgeVerification.mAgeGroup(+0x18) 分流：
        //   0→unSubmittedStateLink(+0x80)，1/2→minorStateLink(+0x88)，3→majorStateLink(+0x90)。
        //   旧版伪造 DATA={"result":"OK"} 缺 age_group → mAgeGroup=0 → 转进 unSubmitted 态，
        //   再手动 pres.Open() 弹完成对话框 = 两套流程打架。而 transitionOk 的真身是
        //   HcShopCompletePurchaseState.<Init>b__5_0 = 共享 thunk 0x426C910 =
        //   Transition(this.returnStateLink /*+0x80*/)，只有状态机真处于完成态才有效；
        //   故 OK 必卡，换成 no-op 也只是关掉对话框、状态机仍停在错误的态 → 商店冻结。
        //   正确链路：verifyAge(age_group=3 ADULT) → major → Confirm20 → registerAge(false,…)
        //   → Purchase → OnComplete → CompletePurchaseState.OnStateBegin(0x426EE20) → Sync
        //   协程 → presenter.Open()（游戏自己弹）→ OK → Transition(returnStateLink) 回商店。
        // ---- v2.2.5 直调捕获链 ----
        private static object _verifyAgeSuccess;
        private static object _registerAgeSuccess;
        private static DateTime _verifyAgeAt, _registerAgeAt;
        private const string AgeVerifyJson = "{\"age_group\":3,\"birthday\":\"1990-01-01\",\"limit\":0}";

        // v2.2.7：v2.2.6 的裸内存读（委托 +0x18 → MethodInfo +0x10）在布局不符时触发
        // 不可捕获的 AccessViolation 直接崩游戏——撤掉，改走 interop 原生安全路径：
        // TryCast<Il2CppSystem.Delegate>() → Method.Name。
        private static string DescribeIl2CppDelegate(object del)
        {
            if (del == null) return "<null>";
            try
            {
                // 托管委托（含 DelegateSupport 转换产物）：直接读 Method
                if (del is Delegate d && d.Method != null)
                    return (d.Method.DeclaringType != null ? d.Method.DeclaringType.Name + "." : "") + d.Method.Name;
                if (del is Il2CppInterop.Runtime.InteropTypes.Il2CppObjectBase o)
                {
                    var dl = o.TryCast<Il2CppSystem.Delegate>();
                    if (dl != null && dl.Method != null)
                        return (dl.Method.DeclaringType != null ? dl.Method.DeclaringType.Name + "." : "") + dl.Method.Name;
                    return "<il2cpp:" + o.GetType().Name + ">";
                }
                return "<managed:" + del.GetType().Name + ">";
            }
            catch (Exception e) { return "<err:" + e.GetType().Name + ":" + e.Message + ">"; }
        }

        private static void VerifyAgeCapturePrefix(object onSuccess)
        {
            if (onSuccess == null) return;
            _verifyAgeSuccess = onSuccess;
            _verifyAgeAt = DateTime.UtcNow;
            Note("Pay.verifyAge", "captured onSuccess th=" + Thread.CurrentThread.ManagedThreadId
                + " cb=" + DescribeIl2CppDelegate(onSuccess));
        }

        private static void RegisterAgeCapturePrefix(object onSuccess)
        {
            if (onSuccess == null) return;
            _registerAgeSuccess = onSuccess;
            _registerAgeAt = DateTime.UtcNow;
            Note("Pay.registerAge", "captured onSuccess th=" + Thread.CurrentThread.ManagedThreadId
                + " cb=" + DescribeIl2CppDelegate(onSuccess));
        }

        // 构造 AgeVerification（ctor(string) → init() → postfix 强制 mAgeGroup=3）
        private static object BuildAgeVerification()
        {
            var ageT = MetadataCache.TypeByName("GreeGameLib.AgeVerification")
                ?? MetadataCache.TypeByName("AgeVerification");
            return ageT != null ? Activator.CreateInstance(ageT, AgeVerifyJson) : null;
        }

        // 直调捕获的委托：argFactory 返回 null = 无参 Action；60s TTL 防串流程
        private static bool InvokeCapturedCallback(object del, DateTime at, Func<object> argFactory, string tag)
        {
            try
            {
                if (del == null) { Note(tag, "no captured delegate"); return false; }
                if ((DateTime.UtcNow - at).TotalSeconds > 60) { Note(tag, "captured delegate stale"); return false; }
                var inv = del.GetType().GetMethod("Invoke", BF | BindingFlags.Public | BindingFlags.Instance);
                if (inv == null) { Note(tag, "Invoke not found on " + del.GetType().Name); return false; }
                var ps = inv.GetParameters();
                if (ps.Length == 0)
                    inv.Invoke(del, Array.Empty<object>());
                else
                {
                    var arg = argFactory != null ? argFactory() : null;
                    if (arg == null) { Note(tag, "arg build failed"); return false; }
                    inv.Invoke(del, new[] { arg });
                }
                Note(tag, "direct invoked(" + ps.Length + " args) OK");
                return true;
            }
            catch (Exception e)
            {
                Log.LogWarning("[ShopFix] " + tag + ": " + e.GetType().Name + ": " + e.Message);
                return false;
            }
        }

        // AgeVerification.init 后置：mAgeGroup(+0x18, int) 强制为 3（AGE_GROUP_ADULT）。
        // il2cpp 对象字段直接按偏移写，绕开 readAs* 的 JSON 格式/类型不确定性。
        private static void AgeVerifyInitPostfix(object __instance)
        {
            try
            {
                if (__instance is Il2CppInterop.Runtime.InteropTypes.Il2CppObjectBase o && o.Pointer != IntPtr.Zero)
                {
                    System.Runtime.InteropServices.Marshal.WriteInt32(o.Pointer, 0x18, 3);
                    Note("AgeVerify", "init postfix mAgeGroup forced 3 th=" + Thread.CurrentThread.ManagedThreadId);
                }
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] AgeVerifyInitPostfix: " + e.Message); }
        }

        private static bool GGLDoCallbackPrefix(object[] __args)
        {
            try
            {
                var json = __args != null && __args.Length > 0 ? (__args[0] as string) : null;
                var type = __args != null && __args.Length > 1 ? (__args[1] as string) : null;
                Note("GGL.doCallback", "type=" + type + " th=" + Thread.CurrentThread.ManagedThreadId + " json=" + (json == null ? "<null>" : json.Length > 300 ? json.Substring(0, 300) : json));
                if (json != null && type != null && json.Contains("RESULT\":\"FAILED"))
                {
                    // v2.2.5 首选：直调捕获的 onSuccess（构造 AgeVerification，init postfix 会
                    // 强制 mAgeGroup=3）；捕获缺失/过期再退回根级 data + ExecCallback。
                    // 根因（反汇编实证）：PluginObjectBase..ctor(string) 用 MiniJSON 解码
                    // **根对象**，AgeVerification.init 在根上 readAsInt("age_group")——键必须在根上。
                    string data = null;
                    if (type.StartsWith("verifyAge"))
                    {
                        if (InvokeCapturedCallback(_verifyAgeSuccess, _verifyAgeAt, BuildAgeVerification, "GGL.direct.verifyAge"))
                        {
                            _forceMajorTransition = true; // v2.3.1：帧末由 PayLateUpdatePrefix 强制 major 转移
                            return false; // 短路原 FAILED 回调
                        }
                        data = "{\"age_group\":3,\"birthday\":\"1990-01-01\",\"limit\":0}";
                    }
                    else if (type.StartsWith("registerAge") || type.StartsWith("queryOrder")
                        || type.StartsWith("submit") || type.StartsWith("querySubmitted")
                        || type.StartsWith("confirm") || type.Contains("urchase"))
                    {
                        if (type.StartsWith("registerAge") && InvokeCapturedCallback(_registerAgeSuccess, _registerAgeAt, null, "GGL.direct.registerAge"))
                            return false;
                        data = "{\"result\":\"OK\"}";
                    }
                    if (data != null)
                    {
                        InvokeGGLCallback(type, "{\"DATA\":" + data + ",\"RESULT\":\"SUCCESS\"}");
                        Note("GGL.doCallback", "FAILED -> SUCCESS type=" + type + " data=" + data);
                        return false; // 短路原 FAILED 回调（不弹 1000）
                    }
                }
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] GGL.doCallback: " + e.Message); }
            return true; // 不短路
        }

        // 直调 GGLReceiver.ExecCallback(type, message, SUCCESS)——复用原生查表逻辑
        // （_cbTable 是 il2cpp 字典代理，System 反射直读不可靠，故不自己查表）。
        private static bool InvokeGGLCallback(string type, string successJson)
        {
            try
            {
                var ggl = MetadataCache.TypeByName("GGLReceiver");
                if (ggl == null) return false;
                // interop 下私有静态字段反射不可靠（_instance null 实证）——
                // 改用公开静态属性 get_Receiver 拿单例
                var instMi = ggl.GetMethod("get_Receiver", BF | BindingFlags.Static);
                var instance = instMi?.Invoke(null, null);
                if (instance == null) { Note("GGL.invoke", "Receiver getter null"); return false; }
                var resultType = ggl.GetNestedType("Result") ?? AccessTools.Inner(ggl, "Result");
                if (resultType == null) { Note("GGL.invoke", "Result enum not found"); return false; }
                Note("GGL.invoke", "Result names: " + string.Join(",", Enum.GetNames(resultType)));
                // interop 枚举无 'SUCCESS' 名（实证）——按数值构造（惯例 Success=0/Failed=1）
                var success = Enum.ToObject(resultType, 0);
                var exec = ggl.GetMethod("ExecCallback", BF, null, new[] { typeof(string), typeof(string), resultType }, null);
                if (exec == null) { Note("GGL.invoke", "ExecCallback not found"); return false; }
                var r = exec.Invoke(instance, new[] { type, successJson, success });
                Note("GGL.invoke", "ExecCallback type=" + type + " returned=" + (r?.ToString() ?? "<null>"));
                return r is bool b && b;
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] InvokeGGLCallback: " + e); return false; }
        }

        private static (bool ok, string body) PostPurchase(long pid)
        {
            using var req = new HttpRequestMessage(HttpMethod.Post, _purchaseUrl)
            {
                Content = new StringContent("{\"productId\":" + pid + "}", Encoding.UTF8, "application/json"),
            };
            var resp = _http.SendAsync(req).GetAwaiter().GetResult();
            var body = resp.Content.ReadAsStringAsync().GetAwaiter().GetResult();
            return (resp.IsSuccessStatusCode, body);
        }

        // Order 从 JSON 构造（native 解析键：KEY_PURCHASE_ID/KEY_PRODUCT_ID/KEY_PURCHASE_STATUS…）
        private static object MakeOrder(long pid, string purchaseId)
        {
            var t = MetadataCache.TypeByName("GreeGameLib.Order");
            if (t == null) throw new InvalidOperationException("GreeGameLib.Order not found");
            var json = "{\"purchase_id\":\"" + purchaseId + "\",\"product_id\":\"" + pid +
                       "\",\"purchase_status\":4,\"purchase_token\":\"local\",\"receipt\":\"local\"}";
            var ctor = AccessTools.Constructor(t, new[] { typeof(string) });
            return ctor?.Invoke(new object[] { json });
        }

        // MakeOrder 的字符串 productId 版（订阅 SKU 非数字）。
        private static object MakeOrderStr(string productId, string purchaseId)
        {
            var t = MetadataCache.TypeByName("GreeGameLib.Order");
            if (t == null) throw new InvalidOperationException("GreeGameLib.Order not found");
            var json = "{\"purchase_id\":\"" + purchaseId + "\",\"product_id\":\"" + productId +
                       "\",\"purchase_status\":4,\"purchase_token\":\"local\",\"receipt\":\"local\"}";
            var ctor = AccessTools.Constructor(t, new[] { typeof(string) });
            return ctor?.Invoke(new object[] { json });
        }

        private static string SubscriptionMasterProductId(string productId)
        {
            switch (productId)
            {
                case "com.heavenburnsred.subscription.lite1":
                case "115094001":
                    return "115094001";
                case "com.heavenburnsred.subscription.premium1":
                case "115094002":
                    return "115094002";
                default:
                    return null;
            }
        }

        // HC 商店订阅入口解锁：官方 Steam 版把 isBlockingSubscription 置 true
        // 弹「無法在Steam版訂閱月費方案」——方案/契约的 native 流程完整保留。
        private static void SubUnblockPostfix(object __instance)
        {
            try
            {
                var t = __instance.GetType();
                var p = t.GetProperty("isBlockingSubscription", BF);
                if (p != null && p.CanWrite) { p.SetValue(__instance, false); return; }
                var f = t.GetField("<isBlockingSubscription>k__BackingField", BindingFlags.NonPublic | BindingFlags.Instance);
                f?.SetValue(__instance, false);
            }
            catch { }
        }

        // 订阅产品的本地 master 快照窗口早已关闭（release.subscription_202509_*
        // 打包进客户端的静态快照）——服务器侧按官服窗口判 open 的产品强制放行。
        private static void SubRepoValidTermPostfix(object __instance, object product, ref bool __result)
        {
            if (__result || !_installed) return;
            try
            {
                var pid = product?.GetType().GetMethod("getProductId")?.Invoke(product, null) as string;
                if (string.IsNullOrEmpty(pid) || !pid.StartsWith("com.heavenburnsred.subscription", StringComparison.Ordinal)) return;
                __result = true;
                Note("Sub.Repo.IsValidTerm", "pid=" + pid);
            }
            catch { }
        }

        private static bool SubStatusByTypePrefix(object __instance, object[] __args, ref Lily.DomainSubscriptionStatus __result)
        {
            if (!_installed) return true;
            var lookupStarted = _profileMonthlyEntry ? System.Diagnostics.Stopwatch.GetTimestamp() : 0;
            try
            {
                var productId = Convert.ToInt32(__args[0]) switch
                {
                    1 => "115094001",
                    2 => "115094002",
                    _ => null
                };
                if (productId == null) return true;
                var statuses = __instance as Lily.DomainSubscriptionStatusRepository;
                if (statuses == null) return true;
                var status = statuses.GetOrNull(productId);
                if (status == null)
                {
                    Note("Sub.status.byType", "type=" + Convert.ToInt32(__args[0]) + " product=" + productId + " status=NULL");
                    return true;
                }
                __result = status;
                return false;
            }
            catch (Exception e) { Note("Sub.status.byType", "ERR " + e.Message); return true; }
            finally
            {
                if (lookupStarted != 0)
                {
                    Interlocked.Increment(ref _statusLookupCalls);
                    Interlocked.Add(ref _statusLookupTicks, System.Diagnostics.Stopwatch.GetTimestamp() - lookupStarted);
                }
            }
        }

        // 订阅产品列表播种：原生 Sync 走 native 支付网关（Steam 版不可达），
        // 改由本地 master 的 dummy 产品清单填充（productId 与 MasterSubscription 匹配；
        // net.wfs.lily.dev/qa 测试 SKU 不加 IsValidTerm 放行，保持原生隐藏）。
        private static bool SubSyncPrefix(object __instance, object[] __args)
        {
            try
            {
                if (!_installed || __instance == null) return false; // 走原生
                var t = __instance.GetType();
                var gen = t.GetMethod("GenerateDummyProductList", BF);
                var upd = t.GetMethod("Update", BF);
                if (gen == null || upd == null) return false;
                var list = gen.Invoke(__instance, null);
                if (list == null) return false;
                _subDummyListCache = list; // 供 UpdateProductItems 注入点复用
                upd.Invoke(__instance, new[] { list });
                var cb = __args != null && __args.Length > 0 ? __args[0] : null;
                InvokeCallback(cb);
                Note("Sub.sync", "product list seeded + cached");
                return false; // 跳过 native 查询
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] Sub.sync: " + e); return false; }
        }

        // Sync 时生成的 dummy 订阅产品清单缓存（Domain.subscription 静态属性
        // 在 UpdateProductItems 时机可能为 null，不能依赖）
        private static object _subDummyListCache;

        // 原逻辑判定③：MasterBlocker 行 blocker.Subscription（Steam 版 master
        // condition=true 恒封锁）——月费任务页/商店订阅入口的拦截点。订阅结算
        // 已由 lilypad 实现，对 blocker.Subscription 强制放行；其余 blocker 不动。
        private static void SubBlockerRepoPostfix(string masterLabel, ref bool __result)
        {
            if (!_installed || !__result) return;
            if (masterLabel != "blocker.Subscription") return;
            __result = false;
            Note("Sub.blocker", "repo forced open");
        }

        private static void SubBlockerDomPostfix(object __instance, ref bool __result)
        {
            if (!_installed || !__result) return;
            try
            {
                var lbl = __instance?.GetType().GetProperty("label", BF)?.GetValue(__instance) as string;
                if (lbl != "blocker.Subscription") return;
                __result = false;
                Note("Sub.blocker", "dom forced open");
            }
            catch { }
        }

        private static void SubMissionStateBeginPrefix(object __instance)
        {
            if (!_installed) return;
            var entryStarted = _profileMonthlyEntry ? System.Diagnostics.Stopwatch.GetTimestamp() : 0;
            if (entryStarted != 0)
            {
                _monthlyEntryStartedTicks = entryStarted;
                _monthlyEntryFrame = UnityEngine.Time.frameCount;
                _monthlyEntryNumber++;
                _monthlyPrefixTicks = 0;
            }
            try
            {
                RewriteSubscriptionMasterIds();
                // 使用已引用的 interop 类型；TypeByName 会遍历程序集，首次进入可阻塞主线程。
                var statuses = Lily.Domain.subscriptionStatus;
                if (statuses == null) throw new InvalidOperationException("subscription status repository unavailable");
                statuses.GetOrNull("115094001");
                statuses.GetOrNull("115094002");
                var cache = statuses.domainCache;
                if (cache == null) throw new InvalidOperationException("subscription status cache unavailable");
                foreach (var pair in new[] {
                    new[] { "com.heavenburnsred.subscription.lite1", "115094001" },
                    new[] { "com.heavenburnsred.subscription.premium1", "115094002" }
                })
                {
                    var legacy = statuses.GetOrNull(pair[0]);
                    if (legacy == null) continue;
                    var canonical = statuses.GetOrNull(pair[1]);
                    if (canonical != null)
                    {
                        if (canonical.Pointer != legacy.Pointer)
                            Note("Sub.missionBegin", "cache conflict legacy=" + pair[0] + " canonical=" + pair[1]);
                        continue;
                    }
                    cache.Add(pair[1], legacy);
                    legacy.productId = pair[1];
                    cache.Remove(pair[0]);
                    Note("Sub.missionBegin", "migrated " + pair[0] + " -> " + pair[1]);
                }
                Note("Sub.missionBegin", "subscription status cache prepared");
            }
            catch (Exception e) { Note("Sub.missionBegin", "ERR " + (e.InnerException ?? e).Message); }
            finally
            {
                if (entryStarted != 0) _monthlyPrefixTicks = System.Diagnostics.Stopwatch.GetTimestamp() - entryStarted;
            }
        }

        // ---- 订阅诊断插桩：弹窗已过但点击无反应，定位 status 链的断点 ----
        // OnPressedPass 实例诊断：读 onSelectSubscription / hcShowStateLink 是否为 null
        private static bool SubPassDiag2Prefix(object __instance, object[] __args)
        {
            try
            {
                var t = __instance.GetType();
                var cb = t.GetProperty("onSelectSubscription", BF)?.GetValue(__instance);
                var link = t.GetProperty("hcShowStateLink", BF)?.GetValue(__instance);
                var st = __args != null && __args.Length > 0 ? __args[0] : null;
                if (st != null) { _passStatus = st; _passStatusAt = DateTime.UtcNow; }
                // 门控补丁条件应用：仅月费任务实例 + 订阅状态存在（标题界面 st=null 不动）
                if (st != null && t.Name.Contains("Mission")) GatePatchApply();
                try
                {
                    RewriteSubscriptionMasterIds();
                    var domainType = MetadataCache.TypeByName("Lily.Domain");
                    if (st != null)
                    {
                        var idProperty = st.GetType().GetProperty("productId", BF);
                        var originalId = idProperty.GetValue(st) as string;
                        var selectedMaster = st.GetType().GetProperty("firstMasterSubscription", BF).GetValue(st);
                        var masterId = selectedMaster.GetType().GetProperty("ProductId", BF).GetValue(selectedMaster) as string;
                        if (string.IsNullOrEmpty(masterId)) throw new InvalidOperationException("selected subscription master has no product ID");
                        var statusRepository = domainType.GetProperty("subscriptionStatus", BF | BindingFlags.Static).GetValue(null);
                        var getStatus = statusRepository.GetType().GetMethod("GetOrNull", BF, null, new[] { typeof(string) }, null);
                        // Status objects can be cached before master product IDs are aligned.
                        if (!string.Equals(originalId, masterId, StringComparison.Ordinal))
                        {
                            var cachedStatus = getStatus.Invoke(statusRepository, new object[] { originalId }) as Il2CppObjectBase;
                            var canonicalStatus = getStatus.Invoke(statusRepository, new object[] { masterId }) as Il2CppObjectBase;
                            if (cachedStatus?.Pointer != (st as Il2CppObjectBase)?.Pointer || canonicalStatus != null)
                                throw new InvalidOperationException("selected subscription status cache identity mismatch");
                            var cache = statusRepository.GetType().GetProperty("domainCache", BF).GetValue(statusRepository);
                            cache.GetType().GetMethod("Add").Invoke(cache, new object[] { masterId, st });
                            idProperty.SetValue(st, masterId);
                            cache.GetType().GetMethod("Remove", new[] { typeof(string) }).Invoke(cache, new object[] { originalId });
                        }
                        var resolvedStatus = getStatus.Invoke(statusRepository, new object[] { masterId }) as Il2CppObjectBase;
                        if (resolvedStatus?.Pointer != (st as Il2CppObjectBase)?.Pointer)
                            throw new InvalidOperationException("selected subscription status is not available to native presenter");
                        Note("Sub.selection", "clicked=" + originalId + " canonical=" + masterId + " statusCache=matched");
                    }
                    var hcT = MetadataCache.TypeByName("HcShopState") ?? MetadataCache.TypeByName("OniHcShop.HcShopState");
                    if (hcT != null)
                    {
                        var all = UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(hcT));
                        var repoObj = domainType.GetProperty("subscription", BF | BindingFlags.Static).GetValue(null);
                        IntPtr repoPtr = IntPtr.Zero;
                        if (repoObj == null)
                        {
                            repoObj = Activator.CreateInstance(MetadataCache.TypeByName("Lily.DomainSubscriptionRepository"));
                            // 空仓储 → 弹窗 productList 为空 → 打开后是零内容的透明阻断层
                            //（02:50 实测：dlg activeInHierarchy=True 但屏幕无弹窗、点击全被吞）。
                            // 用原生机制灌入：GenerateDummyProductList() + Update(list)。
                            try
                            {
                                PopulateSubscriptionRepoFromGamelib(repoObj, "Sub.pass2");
                            }
                            catch (Exception ge) { Note("Sub.pass2", "dummy populate ERR " + ge.Message); }
                            Note("Sub.pass2", "subscription repo created fresh");
                        }
                        repoPtr = (repoObj as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                        var tryCastMi = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                        foreach (var o in all)
                        {
                            if (!(o is Il2CppObjectBase iob)) continue;
                            var inst = tryCastMi?.MakeGenericMethod(hcT).Invoke(iob, null);
                            var ptr = (inst as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                            if (ptr == IntPtr.Zero) continue;
                            var curShowcase = System.Runtime.InteropServices.Marshal.ReadIntPtr(ptr, 0x118);
                            if (curShowcase == IntPtr.Zero && repoPtr != IntPtr.Zero)
                            {
                                System.Runtime.InteropServices.Marshal.WriteIntPtr(ptr, 0x118, repoPtr);
                                Note("Sub.pass2", "subscriptionShowcase wired into HcShopState");
                            }
                        }
                    }
                }
                catch (Exception ex) { Note("Sub.pass2", "showcase wire ERR " + ex.Message); }
                Note("Sub.pass2", "status=" + (st == null ? "NULL" : "ok")
                    + " onSelectSubscription=" + (cb == null ? "NULL" : "ok")
                    + " hcShowStateLink=" + (link == null ? "NULL" : "ok"));
            }
            catch (Exception e) { Note("Sub.pass2", "diag error " + e.Message); }
            return true;
        }

        // OnPressedPass 捕获的订阅状态（供 HcShopState.OnStateBegin postfix 写入模块）
        private static object _passStatus;
        private static DateTime _passStatusAt;

        // 期限票池自动开启：IsActive postfix——服务端 scope 内的池子强制 active。
        // DomainActiveLotteryShopRepository 的数据来自登录 envelope 的 lotteryShop 列表，
        // 但该列表在登录时构建，若构建时 scope 尚未就绪（或池子在会话中途开放），
        // 持票的新池会被 IsActive=False 卡住。语义：服务器 open 判定 +
        // 客户端 get_IsForceHide 持票判定，两者都过才显示。
        private static void SubIsActiveDiagPostfix(long targetId, ref bool __result)
        {
            try
            {
                if (__result || !_installed) return;
                if (!_poolScope.ContainsKey(targetId)) return; // 仅补服务器判定开放的池
                __result = true;
            }
            catch { }
        }

        // OnPressedPass postfix：无条件还原门控补丁（防止补丁泄漏到其它入口）
        private static void SubPassGateRestorePostfix()
        {
            GatePatchRestore();
        }

        // 订阅产品列表：Steam 版原生网关静默失败（HcShopStateModule.
        // UpdateSubscriptionProductList 的等待点，加载圈出现即消失的原因）——
        // 用 Domain.subscription 的 dummy 清单（本地 master 生成，productId 与
        // MasterSubscription 匹配）fabricate 成功回调，跳过 native 网关。
        private static bool SubQuerySubProductsPrefix(object[] __args)
        {
            try
            {
                if (!_installed || __args == null || __args.Length < 1) return false;
                var repo = MetadataCache.TypeByName("Lily.Domain")?.GetProperty("subscription", BF)?.GetValue(null);
                var list = repo?.GetType().GetMethod("GenerateDummyProductList", BF)?.Invoke(repo, null);
                if (list == null) { Note("Sub.qSubProducts", "dummy list unavailable → native"); return false; }
                InvokeCallback(__args[0], list);
                Note("Sub.qSubProducts", "fabricated product list");
                return false; // 跳过 native 网关
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] Sub.qSubProducts: " + e); return false; }
        }

        // HcShopStateModule.UpdateSubscriptionProductList 协程拦截：跳过原生异步
        // 网关（Steam 版必失败），同步注入 dummy 列表并置加载完成标志。
        private static bool SubUpdateSubProductsPrefix(object __instance, object[] __args)
        {
            try
            {
                if (!_installed || __instance == null) return false;
                var t = __instance.GetType();
                var repo = MetadataCache.TypeByName("Lily.Domain")?.GetProperty("subscription", BF)?.GetValue(null);
                var list = repo?.GetType().GetMethod("GenerateDummyProductList", BF)?.Invoke(repo, null);
                if (list == null) { Note("Sub.updSubProducts", "dummy list unavailable → native"); return false; }
                t.GetMethod("UpdateSubscriptionItems", BF)?.Invoke(__instance, new[] { list });
                t.GetProperty("isSubscriptionProductListLoaded", BF)?.SetValue(__instance, true);
                Note("Sub.updSubProducts", "items injected + loaded flag set");
                return false; // 跳过原生协程
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] Sub.updSubProducts: " + e); return false; }
        }

        // UpdateProductItems postfix：普通商品处理后（订阅协程的死亡点之后）
        // 直接注入订阅商品列表并置加载完成标志 —— 不依赖任何原生订阅网关。
        private static void SubProductItemsPostfix(object __instance, object[] __args)
        {
            try
            {
                if (!_installed || __instance == null) return;
                var t = __instance.GetType();
                var loaded = t.GetProperty("isSubscriptionProductListLoaded", BF);
                if (loaded != null && true.Equals(loaded.GetValue(__instance))) return; // 已注入过
                // 优先用 Sync 时缓存的清单（Domain.subscription 静态属性此时可能为 null）
                var list = _subDummyListCache;
                if (list == null)
                {
                    var repo = MetadataCache.TypeByName("Lily.Domain")?.GetProperty("subscription", BF)?.GetValue(null);
                    list = repo?.GetType().GetMethod("GenerateDummyProductList", BF)?.Invoke(repo, null);
                }
                if (list == null) { Note("Sub.prodItems", "dummy list unavailable"); return; }
                t.GetMethod("UpdateSubscriptionItems", BF)?.Invoke(__instance, new[] { list });
                loaded?.SetValue(__instance, true);
                Note("Sub.prodItems", "subscription items injected + loaded flag");
            }
            catch (Exception e) { Note("Sub.prodItems", "ERR " + e.Message); }
        }

        private static object _earlyPresenter;
        private static MethodInfo _loadMethodCache;
        private static string _loadMethodSrc;
        private static Type _subStateT;
        private static object _subData;   // mainLC 灌好的 Data，供订阅状态自带 presenter 补接
        // Open 执行后的弹窗激活状态观察（只读轮询，定位"无异常但无弹窗"）
        private static UnityEngine.Object _lastDlgObj;
        private static DateTime _dlgWatchUntil = DateTime.MinValue;
        private static DateTime _dlgWatchNext = DateTime.MinValue;
        private static bool _subMasterRewritten;
        // 控制 Steam 订阅数据交接，不控制 UI 动画。Steam 未初始化 presenter/dialog，
        // 因此保留补充接线与场景实例过滤；窗口显示使用原生 In/Out。
        private static bool NativeDialogMode = false;
        // prefab 资产指针（dlgCands 里 <asset> 候选）：等待原生 Load 真身时排除它
        private static IntPtr _assetDlgPtr;
        private static OniHcShop.HCShopSubscriptionState _nativeSubscriptionState;
        private static object _nativeSubscriptionPresenter;
        private static string _nativeSubscriptionProductId;
        private static IntPtr _nativeEntityDialog;
        private static IntPtr _nativeEntityObserved;
        private static IntPtr _nativeDataObserved;
        private static UnityEngine.GameObject _subscriptionDialogRoot;
        private static readonly NativeSubscriptionDialogPresentation _nativeDialogPresentation =
            new NativeSubscriptionDialogPresentation(message => Note("Sub.nativeDialog", message));

        private static void FillNativeSubscriptionEntity()
        {
            if (_nativeSubscriptionState == null || _nativeSubscriptionPresenter == null || _lastDlgObj == null) return;
            var current = _nativeSubscriptionState.stateMachine?.currentState;
            if (current == null || current.Pointer != _nativeSubscriptionState.state.Pointer) return;
            try
            {
                var activeData = _nativeSubscriptionPresenter.GetType().GetProperty("data", BF)?.GetValue(_nativeSubscriptionPresenter) as Il2CppObjectBase
                    ?? throw new InvalidOperationException("active subscription presenter has no Data");
                _subData = activeData;
                var dialog = (Il2CppObjectBase)_lastDlgObj;
                var dialogType = _lastDlgObj.GetType();
                var entity = dialogType.GetProperty("entity", BF)?.GetValue(_lastDlgObj) as Il2CppObjectBase;
                if (entity == null && _nativeEntityDialog != dialog.Pointer)
                {
                    _nativeEntityDialog = dialog.Pointer;
                    MethodByParams(_nativeSubscriptionPresenter.GetType(), "Open", 0).Invoke(_nativeSubscriptionPresenter, null);
                    entity = dialogType.GetProperty("entity", BF)?.GetValue(_lastDlgObj) as Il2CppObjectBase;
                    if (entity == null) throw new InvalidOperationException("native Open returned without an Entity");
                }
                if (entity == null || (entity.Pointer == _nativeEntityObserved && activeData.Pointer == _nativeDataObserved)) return;
                var buttonEntity = entity.GetType().GetProperty("btnSupplement", BF)?.GetValue(entity);
                var action = buttonEntity?.GetType().GetProperty("onClick", BF)?.GetValue(buttonEntity) as Il2CppObjectBase;
                var expected = activeData.GetType().GetProperty("transitionItemDetail", BF)?.GetValue(activeData) as Il2CppObjectBase;
                var button = dialogType.GetProperty("btnSupplement", BF)?.GetValue(_lastDlgObj);
                var boundAction = button?.GetType().GetProperty("OnClick", BF)?.GetValue(button) as Il2CppObjectBase;
                var boundTarget = boundAction?.GetType().GetProperty("Target", BF)?.GetValue(boundAction) as Il2CppObjectBase;
                // XIUIButton.Set(ActionEntity) wraps action.Invoke in a new Action (RVA 0x42a8fbb).
                if (action == null || expected == null || boundAction == null || boundTarget == null
                    || action.Pointer != expected.Pointer || boundTarget.Pointer != expected.Pointer)
                    throw new InvalidOperationException("Entity button callback mismatch: entity=" + action?.Pointer
                        + " expected=" + expected?.Pointer + " bound=" + boundAction?.Pointer + " target=" + boundTarget?.Pointer);
                var showcase = activeData.GetType().GetProperty("showcase", BF)?.GetValue(activeData);
                var selectedId = showcase?.GetType().GetProperty("selectedProductId", BF)?.GetValue(showcase) as string;
                var domainType = MetadataCache.TypeByName("Lily.Domain");
                var statuses = domainType.GetProperty("subscriptionStatus", BF | BindingFlags.Static).GetValue(null);
                var status = statuses.GetType().GetMethod("GetOrNull", BF, null, new[] { typeof(string) }, null)
                    .Invoke(statuses, new object[] { selectedId });
                var joined = status?.GetType().GetProperty("isJoined", BF)?.GetValue(status);
                var statusMaster = status?.GetType().GetProperty("master", BF)?.GetValue(status);
                var statusUser = status?.GetType().GetProperty("user", BF)?.GetValue(status);
                Note("Sub.status", "selected=" + selectedId
                    + " masterProduct=" + statusMaster?.GetType().GetProperty("ProductId", BF)?.GetValue(statusMaster)
                    + " masterLabel=" + statusMaster?.GetType().GetProperty("Label", BF)?.GetValue(statusMaster)
                    + " user=" + (statusUser == null ? "missing" : "present")
                    + " userKey=" + statusUser?.GetType().GetProperty("_subscriptionLabel", BF)?.GetValue(statusUser)
                    + " enabled=" + statusUser?.GetType().GetProperty("_isEnabled", BF)?.GetValue(statusUser)
                    + " joined=" + joined);
                var repositoryType = MetadataCache.TypeByName("Lily.DomainSubscriptionRepository");
                var repository = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes)
                    .MakeGenericMethod(repositoryType).Invoke(showcase, null);
                var blocked = repositoryType.GetProperty("isBlock", BF)?.GetValue(repository);
                bool allow = selectedId == _nativeSubscriptionProductId && joined is false && blocked is false;
                // Steam Open locks btnSupplement unconditionally after Initialize (RVA 0xeebe68).
                button.GetType().GetProperty("isLock", BF).SetValue(button, !allow);
                _nativeEntityObserved = entity.Pointer;
                _nativeDataObserved = activeData.Pointer;
                Note("Sub.entity", "native Entity bound: product=" + selectedId + " action=transitionItemDetail joined="
                    + joined + " blocked=" + blocked + " supplementUnlocked=" + allow
                    + " lockReadback=" + button.GetType().GetProperty("isLock", BF).GetValue(button));
                RebuildNativeSubscriptionButtonLayout(button as UnityEngine.Component);
            }
            catch (Exception e) { Note("Sub.entity", "bind failed: " + (e.InnerException ?? e).Message); }
        }

        private static void RebuildNativeSubscriptionButtonLayout(UnityEngine.Component button)
        {
            try
            {
                if (button == null || _subscriptionDialogRoot == null) return;
                var dialogType = _lastDlgObj.GetType();
                var price = dialogType.GetProperty("subscriptionPrice", BF)?.GetValue(_lastDlgObj) as UnityEngine.Component;
                var free = dialogType.GetProperty("visibleFreeFirstTime", BF)?.GetValue(_lastDlgObj) as UnityEngine.Component;
                var root = _subscriptionDialogRoot.transform;
                var layoutRoot = button.transform;
                foreach (var sibling in new[] { price, free })
                {
                    if (sibling == null || !sibling.transform.IsChildOf(root)) return;
                    while (layoutRoot != null && !sibling.transform.IsChildOf(layoutRoot))
                        layoutRoot = layoutRoot.parent;
                }
                if (layoutRoot == null || layoutRoot.Pointer == root.Pointer || !layoutRoot.IsChildOf(root)) return;
                var rect = layoutRoot.TryCast<UnityEngine.RectTransform>();
                if (rect == null) return;
                // Entity visibility changes after reparenting can leave native layout groups dirty.
                UnityEngine.UI.LayoutRebuilder.ForceRebuildLayoutImmediate(rect);
                UnityEngine.Canvas.ForceUpdateCanvases();
                var groups = layoutRoot.GetComponentsInChildren<UnityEngine.UI.LayoutGroup>(true);
                Note("Sub.layout", "rebuilt=" + layoutRoot.name + " groups=" + groups.Length + " rect=" + rect.rect);
                foreach (var text in layoutRoot.GetComponentsInChildren<UnityEngine.UI.Text>(true))
                {
                    var rt = text.rectTransform;
                    Note("Sub.layout", "text=" + text.text + " node=" + text.name + " active=" + text.gameObject.activeInHierarchy
                        + " pos=" + rt.anchoredPosition + " rect=" + rt.rect + " scale=" + rt.lossyScale
                        + " font=" + text.fontSize + " align=" + text.alignment + " preferred=" + text.preferredWidth + "," + text.preferredHeight);
                }
                var frame = dialogType.GetProperty("btnFrame", BF)?.GetValue(_lastDlgObj);
                Note("Sub.layout", "frame=" + frame?.GetType().GetProperty("Label", BF)?.GetValue(frame)
                    + " price=" + price?.GetType().GetProperty("Text", BF)?.GetValue(price)
                    + " free=" + free?.GetType().GetProperty("IsVisible", BF)?.GetValue(free));
                for (var node = button.transform; node != null; node = node.parent)
                {
                    var group = node.GetComponent<UnityEngine.CanvasGroup>();
                    var rt = node.TryCast<UnityEngine.RectTransform>();
                    Note("Sub.layout", "buttonPath=" + node.name + " active=" + node.gameObject.activeInHierarchy
                        + " pos=" + rt?.anchoredPosition + " rect=" + rt?.rect
                        + " alpha=" + group?.alpha + " interactable=" + group?.interactable + " raycasts=" + group?.blocksRaycasts);
                    if (node.Pointer == root.Pointer) break;
                }
            }
            catch (Exception e) { Note("Sub.layout", "layout failed: " + (e.InnerException ?? e).Message); }
        }

        // 保留完整原生实例，数据接线完成且订阅状态仍活动时才显示。
        private static void ApplyNativeDialogFixes()
        {
            try
            {
                PresentNativeDialogUnderRoot();
                FillNativeSubscriptionEntity();
                if (_lastDlgObj is not Lily.UISubscriptionPlanDialog dialog || dialog.entity == null
                    || dialog.entity.Pointer != _nativeEntityObserved || _nativeSubscriptionState == null) return;
                var current = _nativeSubscriptionState.stateMachine?.currentState;
                if (current == null || current.Pointer != _nativeSubscriptionState.state.Pointer) return;
                _nativeDialogPresentation.Show(dialog, _nativeEntityObserved);
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] native subscription presentation: " + e.Message); }
        }

        // Steam 需要 Overlay 渲染宿主；只移动窗口根，保留动画绑定路径和 Canvas。
        private static void PresentNativeDialogUnderRoot()
        {
            if (_lastDlgObj is not Lily.UISubscriptionPlanDialog dialog) return;
            _nativeDialogPresentation.Prepare(dialog);
            _subscriptionDialogRoot = _nativeDialogPresentation.Root;
        }

        private static void ReparentCloneToMissionCanvas(object dlgInst, string tag)
        {
            try
            {
                if (dlgInst is not Lily.UISubscriptionPlanDialog dialog) return;
                _nativeDialogPresentation.Prepare(dialog);
                _subscriptionDialogRoot = _nativeDialogPresentation.Root;
                Note(tag, "native dialog display host ready; hierarchy and animation controllers preserved");
            }
            catch (Exception e) { Log.LogWarning("[ShopFix] native subscription host: " + e.Message); }
        }

        private static object InstantiateDialogClone(string tag)
        {
            try
            {
                var dlgT3 = MetadataCache.TypeByName("Lily.UISubscriptionPlanDialog") ?? MetadataCache.TypeByName("UISubscriptionPlanDialog");
                object castToDlg(object o)
                {
                    if (o == null || dlgT3 == null) return null;
                    var mi = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                    var mm = mi?.MakeGenericMethod(dlgT3);
                    return mm?.Invoke(o, null);
                }
                UnityEngine.GameObject prefab = null;
                // 正式管线：Addressables 加载 prefab——自动解析 15 个依赖 bundle（图集
                // 齐全）。裸 Instantiate 内存资产会丢全部 sprite（sprite=NULL 隐形根因，
                // 16:29 gfxSample 实锤：planBgImage sprite=NULL）。
                try
                {
                    var aaT = MetadataCache.TypeByName("UnityEngine.AddressableAssets.Addressables");
                    var loadM = aaT?.GetMethods().FirstOrDefault(mm =>
                        mm.Name == "LoadAssetAsync" && mm.IsGenericMethodDefinition
                        && mm.GetParameters().Length == 1
                        && mm.GetParameters()[0].ParameterType.Name == "Object"); // Il2CppSystem.Object（key 重载）
                    Note(tag, "Addressables resolve: aaT=" + (aaT == null ? "NULL" : aaT.FullName)
                        + " loadM=" + (loadM == null ? "NULL" : "ok"));
                    if (loadM == null && aaT != null)
                    {
                        var overs = aaT.GetMethods().Where(mm => mm.Name == "LoadAssetAsync")
                            .Select(mm => "<" + mm.GetGenericArguments()[0].Name + ">("
                                + string.Join(",", mm.GetParameters().Select(p => p.ParameterType.Name)) + ")");
                        Note(tag, "LoadAssetAsync overloads: [" + string.Join("][", overs) + "]");
                    }
                    if (loadM != null)
                    {
                        // key 是 Il2CppSystem.Object → 用 il2cpp 字符串指针包装
                        var keyStr = Il2CppInterop.Runtime.IL2CPP.il2cpp_string_new("UI/UISubscriptionPlanDialog");
                        var keyObj = Activator.CreateInstance(loadM.GetParameters()[0].ParameterType, keyStr);
                        var handle = loadM.MakeGenericMethod(typeof(UnityEngine.GameObject))
                            .Invoke(null, new object[] { keyObj });
                        var hTy = handle.GetType();
                        hTy.GetMethod("WaitForCompletion")?.Invoke(handle, null);
                        prefab = hTy.GetProperty("Result")?.GetValue(handle) as UnityEngine.GameObject;
                        Note(tag, "Addressables load: " + (prefab == null ? "FAILED" : "ok"));
                    }
                }
                catch (Exception ae) { Note(tag, "Addressables ERR " + ae.Message); }
                if (prefab == null)
                {
                    // 保底：内存里的 prefab 资产（sprite 引用可能为 NULL，仅保证可交互）
                    UnityEngine.Object[] found = dlgT3 != null ? UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(dlgT3)) : null;
                    if (found == null || found.Length == 0) { Note(tag, "no dialog asset in memory"); return null; }
                    prefab = (castToDlg(found[0]) as UnityEngine.Component)?.gameObject;
                    if (prefab == null) { Note(tag, "asset gameObject null"); return null; }
                    Note(tag, "fallback to bare asset");
                }
                var cloneObj = UnityEngine.Object.Instantiate(prefab);
                var cloneGo = cloneObj as UnityEngine.GameObject;
                if (cloneGo == null) { Note(tag, "clone not GameObject"); return null; }
                cloneGo.name = prefab.name + "(inst)";
                cloneGo.SetActive(true);
                var comp = cloneGo.GetComponent(Il2CppType.From(dlgT3));
                return castToDlg(comp);
            }
            catch (Exception e) { Note(tag, "instantiate ERR " + e.Message); return null; }
        }

        // ---- 运行时对齐客户端 master 的订阅 productId ----
        // 客户端 master 来自官方 CDN（productId 为商店字符串 ID），而 Steam 版
        // 商品列表解析器只接受数字 product_id（字符串 ID 会让整个回调失败）。
        // lilypad 商品表与服务器 masterdata 均已用数字 ID —— 这里把客户端内存里的
        // MasterSubscription.ProductId 改写成同一组数字 ID（纯字段写入，不包装方法）。
        private static void RewriteSubscriptionMasterIds()
        {
            if (_subMasterRewritten) return;
            try
            {
                var inst = Lily.MasterData.Instance;
                if (inst == null) { Note("Sub.master", "MasterData.Instance null (master not loaded yet)"); return; }
                var table = inst.subscription;
                if (table == null) { Note("Sub.master", "subscription table null"); return; }
                // interop 包装下 "list" 私有字段反射取不到（12:47 实测 table.list null）
                // → 直接按 il2cpp 布局裸读：Table.list(0x10) → List._items(0x10)/_size(0x18)
                //   → 数组 data(0x20)；行 ProductId 字符串指针在 0x68
                var tablePtr = table.Pointer;
                if (tablePtr == IntPtr.Zero) { Note("Sub.master", "table ptr null"); return; }
                var listObj = System.Runtime.InteropServices.Marshal.ReadIntPtr(tablePtr, 0x10);
                if (listObj == IntPtr.Zero) { Note("Sub.master", "list obj null"); return; }
                var items = System.Runtime.InteropServices.Marshal.ReadIntPtr(listObj, 0x10);
                int count = System.Runtime.InteropServices.Marshal.ReadInt32(listObj, 0x18);
                if (items == IntPtr.Zero || count <= 0) { Note("Sub.master", "list empty (size=" + count + ")"); return; }
                int n = 0, hits = 0;
                var dump = new System.Text.StringBuilder();
                for (int i = 0; i < count; i++)
                {
                    var rowPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(items, 0x20 + i * 8);
                    if (rowPtr == IntPtr.Zero) continue;
                    n++;
                    // ProductId: string 指针在 0x68 —— 先解引用，长度在 str+0x10，字符在 str+0x14
                    var pidPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(rowPtr, 0x68);
                    if (pidPtr == IntPtr.Zero) continue;
                    int slen = System.Runtime.InteropServices.Marshal.ReadInt32(pidPtr, 0x10);
                    if (slen <= 0 || slen > 128) continue;
                    var pid = System.Runtime.InteropServices.Marshal.PtrToStringUni(pidPtr + 0x14, slen);
                    // 诊断：label(0x18 指针) 与 subscriptionType(0x30) 一起打出来
                    var labelPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(rowPtr, 0x18);
                    var label = "?";
                    if (labelPtr != IntPtr.Zero)
                    {
                        int llen = System.Runtime.InteropServices.Marshal.ReadInt32(labelPtr, 0x10);
                        if (llen > 0 && llen < 128)
                            label = System.Runtime.InteropServices.Marshal.PtrToStringUni(labelPtr + 0x14, llen) ?? "?";
                    }
                    int stype = System.Runtime.InteropServices.Marshal.ReadInt32(rowPtr, 0x30);
                    dump.Append(pid).Append('|').Append(label).Append('|').Append(stype).Append("  ");
                    string np = null;
                    if (pid == "com.heavenburnsred.subscription.lite1") np = "115094001";
                    else if (pid == "com.heavenburnsred.subscription.premium1") np = "115094002";
                    if (np != null)
                    {
                        var master = new FlatbufferNative.MasterSubscription(rowPtr);
                        master.ProductId = np;
                        var updated = master.ProductId;
                        if (!string.Equals(updated, np, StringComparison.Ordinal))
                            throw new InvalidOperationException("MasterSubscription.ProductId setter readback mismatch");
                        hits++;
                    }
                }
                _subMasterRewritten = hits > 0;
                Note("Sub.master", "master rows=" + n + " rewritten=" + hits + " dump: " + dump);
            }
            catch (Exception e) { Note("Sub.master", "ERR " + e.Message); }
        }

        private static void SubShopStateBeginPrefix(object __instance)
        {
            if (NativeDialogMode) return; // 原生模式：不早建 presenter、不触发 Load
            try
            {
                if (!_installed || __instance == null || _passStatus == null) return;
                if ((DateTime.UtcNow - _passStatusAt).TotalSeconds > 10) { _passStatus = null; return; }
                var m = AccessTools.Method(__instance.GetType(), "SetSubscriptionState");
                if (m == null) { Note("Sub.shopStateP", "SetSubscriptionState not found"); return; }
                m.Invoke(__instance, new[] { _passStatus });
                Note("Sub.shopStateP", "SetSubscriptionState invoked natively");
                // 提前创建 presenter + 触发弹窗异步加载
                try
                {
                    var hcPtr = (__instance as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                    var facPtr = hcPtr != IntPtr.Zero ? System.Runtime.InteropServices.Marshal.ReadIntPtr(hcPtr, 0x120) : IntPtr.Zero;
                    object factory = null;
                    if (facPtr != IntPtr.Zero)
                    {
                        var facT = MetadataCache.TypeByName("OniHcShopPresenterFactory") ?? MetadataCache.TypeByName("OniHcShop.OniHcShopPresenterFactory");
                        if (facT != null) factory = Activator.CreateInstance(facT, facPtr);
                    }
                    if (factory != null)
                    {
                        var cm = factory.GetType().GetMethod("CreateUIHcShopSubscriptionPresenter", Type.EmptyTypes);
                        _earlyPresenter = cm?.Invoke(factory, null);
                        if (_earlyPresenter != null)
                        {
                            // 工厂返回的是接口包装（OniHcShop.IUIHcShopSubscriptionPresenter），
                            // 基类链里没有 UIOpenStateModule（02:24 日志：AccessTools 全部解析失败）。
                            // UIOpenStateModule 疑似泛型基类，名字无法直查 →
                            // ① TryCast 到具体类 Lily.UIHcShopSubscriptionPresenter 再遍历；
                            // ② 仍找不到则在已加载程序集中按 OpenStateModule 名字扫描（结果缓存）。
                            MethodInfo loadM = _loadMethodCache; string loadSrc = _loadMethodSrc;
                            object presObj = _earlyPresenter;
                            try
                            {
                                if (loadM == null)
                                {
                                    var concT = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter")
                                        ?? MetadataCache.TypeByName("UIHcShopSubscriptionPresenter")
                                        ?? MetadataCache.TypeByName("OniHcShop.UIHcShopSubscriptionPresenter");
                                    if (concT != null && !concT.IsInstanceOfType(_earlyPresenter))
                                    {
                                        var castM = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                                        var casted = castM?.MakeGenericMethod(concT).Invoke(_earlyPresenter, null);
                                        if (casted != null) presObj = casted;
                                    }
                                    for (var bt = presObj.GetType(); bt != null && loadM == null; bt = bt.BaseType)
                                    {
                                        loadM = AccessTools.Method(bt, "Load");
                                        if (loadM != null) loadSrc = bt.Name + ".Load";
                                    }
                                    if (loadM == null)
                                    {
                                        foreach (var asm in AppDomain.CurrentDomain.GetAssemblies())
                                        {
                                            Type[] ts;
                                            try { ts = asm.GetTypes(); } catch { continue; }
                                            foreach (var t in ts)
                                            {
                                                if (t.Name.IndexOf("OpenStateModule", StringComparison.OrdinalIgnoreCase) < 0) continue;
                                                var m2 = AccessTools.Method(t, "Load");
                                                if (m2 != null && m2.GetParameters().Length == 0 && !m2.IsAbstract)
                                                { loadM = m2; loadSrc = t.FullName + ".Load"; break; }
                                            }
                                            if (loadM != null) break;
                                        }
                                    }
                                    if (loadM != null) { _loadMethodCache = loadM; _loadMethodSrc = loadSrc; }
                                }
                                if (loadM != null && loadM.GetParameters().Length == 0)
                                {
                                    loadM.Invoke(presObj, null);
                                    Note("Sub.shopStateP", loadSrc + " invoked OK");
                                }
                                else Note("Sub.shopStateP", "no Load method anywhere (pres type="
                                    + _earlyPresenter.GetType().FullName + ")");
                            }
                            catch (Exception le2) { Note("Sub.shopStateP", "load2 ERR " + le2.Message); }
                        }
                    }
                }
                catch (Exception pe) { Note("Sub.shopStateP", "early presenter ERR " + pe.Message); }
            }
            catch (Exception e) { Note("Sub.shopStateP", "ERR " + e.Message); }
        }

        // HcShopMainState.Setup postfix：记录订阅直达开关与默认订阅产品
        // Setup(wallet, showcase, subscriptionShowcase, config, presenter,
        //       transitionSubscriptionImmediate, defaultSubscriptionProductId,
        //       transitionShopItemImmediate, defaultShopItemProductId)
        private static void SubMainSetupPostfix(object __instance, object[] __args)
        {
            try
            {
                if (__args == null || __args.Length < 8) { Note("Sub.mainSetup", "arg count " + (__args?.Length ?? 0)); return; }
                Note("Sub.mainSetup",
                    "transitionSubscriptionImmediate=" + __args[5]
                    + " defaultSubscriptionProductId=" + (__args[6] ?? "NULL")
                    + " transitionShopItemImmediate=" + __args[7]);
            }
            catch (Exception e) { Note("Sub.mainSetup", "ERR " + e.Message); }
        }

        // HcShopMainState.OnLoadComplete PREFIX：订阅点击路径下 presenter(+0xD0) 为空，
        // 原生 OnLoadComplete 必然 NRE（→ 会话重置回标题页）。此处跳过它，改为直接
        // 强制 FSM 跳转订阅状态节点（原生链路本该走的一步）。普通打开（presenter 已接线）不受影响。
        private static bool SubMainLoadCompletePrefix(object __instance)
        {
            if (NativeDialogMode) return true; // 原生模式：不跳过原生、不强制跳转、不手工 Setup
            try
            {
                if (!_installed || __instance == null || _passStatus == null) return true;
                if ((DateTime.UtcNow - _passStatusAt).TotalSeconds > 15) { _passStatus = null; return true; }
                var selfPtr = (__instance as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                if (selfPtr == IntPtr.Zero) return true;
                var presenter = System.Runtime.InteropServices.Marshal.ReadIntPtr(selfPtr, 0xD0);
                // 统一走强制路径：23:33 实测强制跳转+接线后订阅状态稳定存活（Information
                // 交互触发、无 NRE 无 Exit）；原生续接即使 transitionSubscriptionImmediate=1
                // 也走 Saving→Connecting→Exit（amputated 分支），不再依赖。
                // presenter 仅记录用于诊断。
                Note("Sub.mainLC", "presenter=" + (presenter != IntPtr.Zero ? "wired" : "null")
                    + " → skip native OnLoadComplete, force subscription state");
                var state = __instance.GetType().GetProperty("state")?.GetValue(__instance)
                    ?? __instance.GetType().GetField("state")?.GetValue(__instance);
                var fsm = state?.GetType().GetProperty("stateMachine")?.GetValue(state)
                    ?? state?.GetType().GetField("stateMachine")?.GetValue(state);
                if (fsm == null) { Note("Sub.mainLC", "fsm not found"); return false; }
                var nativeFsm = fsm as Arbor.ArborFSMInternal;
                if (nativeFsm == null) return false;
                var subT = MetadataCache.TypeByName("OniHcShop.HCShopSubscriptionState")
                    ?? MetadataCache.TypeByName("HCShopSubscriptionState");
                if (subT == null) return false;
                Arbor.State target = null;
                OniHcShop.HCShopSubscriptionState targetBehaviour = null;
                for (var i = 0; i < nativeFsm.stateCount; i++)
                {
                    var candidate = nativeFsm.GetStateFromIndex(i);
                    var behaviour = candidate?.GetBehaviour(Il2CppType.From(subT));
                    var subscription = behaviour?.TryCast<OniHcShop.HCShopSubscriptionState>();
                    if (subscription == null) continue;
                    target = candidate;
                    targetBehaviour = subscription;
                    break;
                }
                if (target == null) { Note("Sub.mainLC", "subscription node not found in FSM"); return false; }
                var tmi = fsm.GetType().GetMethods().FirstOrDefault(mm =>
                    mm.Name == "Transition" && mm.GetParameters().Length == 1
                    && mm.GetParameters()[0].ParameterType.Name == "State");
                if (tmi == null) { Note("Sub.mainLC", "Transition(State) not found"); return false; }
                // 不再立即跳转：订阅状态 OnStateBegin 会原生调 presenter.Open()，
                // 此时弹窗 prefab 仍在异步加载（+0x18 为空）→ Open NRE 挂起。
                // 登记待跳转，由看门狗等 presenter+0x18 就绪后再执行。
                _pendingFsm = null;
                _pendingTarget = null;
                _nativeSubscriptionState = null;
                _nativeSubscriptionPresenter = null;
                _nativeEntityDialog = IntPtr.Zero;
                _nativeEntityObserved = IntPtr.Zero;
                _subData = null;
                // 订阅状态的 Setup/Init 同样从未被接线（presenter 断链模式）——补调：
                // wallet/config/showcase 取自已接线的 HcShopStateModule，presenter 从场景取
                try
                {
                    Func<Type, object, object> castTo = (t, o) =>
                    {
                        try
                        {
                            var m = typeof(Il2CppObjectBase).GetMethod("TryCast", Type.EmptyTypes);
                            return m?.MakeGenericMethod(t).Invoke(o, null);
                        }
                        catch { return null; }
                    };
                    var modT = MetadataCache.TypeByName("OniHcShop.HcShopStateModule") ?? MetadataCache.TypeByName("HcShopStateModule");
                    var hcT2 = MetadataCache.TypeByName("HcShopState") ?? MetadataCache.TypeByName("OniHcShop.HcShopState");
                    UnityEngine.Object[] hcFound = hcT2 != null ? UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(hcT2)) : null;
                    var hcInst = hcFound != null ? hcFound.Select(o => castTo(hcT2, o)).FirstOrDefault(x => x != null) : null;
                    if (hcInst == null) { Note("Sub.mainLC", "HcShopState not found for subSetup"); return false; }
                    // 原始指针读 HcShopState 字段（dump.cs 实证偏移）：
                    // config=0x108 showcase=0x110 subscriptionShowcase=0x118 factory=0x120
                    var hcPtr = (hcInst as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                    var cfgPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(hcPtr, 0x108);
                    var scPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(hcPtr, 0x110);
                    var subPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(hcPtr, 0x118);
                    var facPtr = System.Runtime.InteropServices.Marshal.ReadIntPtr(hcPtr, 0x120);
                    Note("Sub.mainLC", string.Format("ptrs: config=0x{0:X} showcase=0x{1:X} sub=0x{2:X} factory=0x{3:X}",
                        cfgPtr.ToInt64(), scPtr.ToInt64(), subPtr.ToInt64(), facPtr.ToInt64()));
                    Func<string, IntPtr, object> wrap = (typeName, p) =>
                    {
                        try
                        {
                            if (p == IntPtr.Zero) { Note("Sub.mainLC", "wrap skip (null ptr): " + typeName); return null; }
                            var t = MetadataCache.TypeByName(typeName);
                            if (t == null) { Note("Sub.mainLC", "wrap type missing: " + typeName); return null; }
                            return Activator.CreateInstance(t, p);
                        }
                        catch (Exception we) { Note("Sub.mainLC", "wrap ERR " + typeName + ": " + we.Message); return null; }
                    };
                    var config = wrap("HCShopConfig", cfgPtr);
                    var showcase = wrap("Lily.DomainGamelibProductRepository", scPtr);
                    var subShowcase = wrap("Lily.DomainSubscriptionRepository", subPtr);
                    // presenter 走原生工厂（根命名空间，无前缀）
                    var factory = wrap("OniHcShopPresenterFactory", facPtr)
                        ?? wrap("OniHcShop.OniHcShopPresenterFactory", facPtr);
                    object pres = null;
                    if (_earlyPresenter != null)
                    {
                        pres = _earlyPresenter; // 复用提前创建并已触发 Load 的 presenter
                        Note("Sub.mainLC", "reuse early presenter");
                    }
                    else if (factory != null)
                    {
                        var cm = factory.GetType().GetMethod("CreateUIHcShopSubscriptionPresenter", Type.EmptyTypes);
                        if (cm == null) Note("Sub.mainLC", "factory method missing");
                        else
                        {
                            pres = cm.Invoke(factory, null);
                            Note("Sub.mainLC", "factory create presenter → " + (pres != null ? "ok" : "NULL"));
                        }
                    }
                    // Open() 读取 presenter+0x18（UIOpenStateModule._uiInstance = 弹窗实例），
                    // 判空 throw——把场景里的 UISubscriptionPlanDialog 实例接进去
                    if (pres != null)
                    {
                        var presPtr = (pres as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                        var curDlg = presPtr != IntPtr.Zero ? System.Runtime.InteropServices.Marshal.ReadIntPtr(presPtr, 0x18) : IntPtr.Zero;
                        if (curDlg == IntPtr.Zero)
                        {
                            var dlgT3 = MetadataCache.TypeByName("Lily.UISubscriptionPlanDialog") ?? MetadataCache.TypeByName("UISubscriptionPlanDialog");
                            UnityEngine.Object[] dlgFound = dlgT3 != null ? UnityEngine.Object.FindObjectsOfTypeAll(Il2CppType.From(dlgT3)) : null;
                            // FindObjectsOfTypeAll 连 prefab 模板/资产一起返回——模板 Canvas 默认禁用，
                            // 操纵它只会得到透明阻断层（14:12 实测三个禁用 Canvas）。优先取活动场景里的真实实例。
                            var candLog = new System.Text.StringBuilder("dlgCands: ");
                            object dlgInst = null; string pickedScene = "";
                            if (dlgFound != null)
                            {
                                candLog.Append(dlgFound.Length).Append(" ");
                                foreach (var o in dlgFound)
                                {
                                    var w = castTo(dlgT3, o);
                                    if (w == null) continue;
                                    try
                                    {
                                        var go = (w as UnityEngine.Component)?.gameObject;
                                        var sc = go != null ? go.scene : default(UnityEngine.SceneManagement.Scene);
                                        var nm = sc.name ?? "";
                                        candLog.Append('[').Append(nm.Length == 0 ? "<asset>" : nm)
                                            .Append(" loaded=").Append(sc.isLoaded.ToString().ToLowerInvariant()).Append("] ");
                                        if (dlgInst == null && sc.isLoaded && nm.Length > 0)
                                        {
                                            dlgInst = w; pickedScene = nm;
                                        }
                                        else if (_assetDlgPtr == IntPtr.Zero)
                                        {
                                            _assetDlgPtr = (w as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                                        }
                                    }
                                    catch { }
                                }
                                // 决定性修复（15:53 实测）：内存里只有 prefab 资产、从未实例化——
                                // 资产不在任何场景中，永远不渲染（Canvas 默认禁用），Open 多少次都白搭。
                                // 像原生 UILoader 一样 Instantiate 出真实克隆再接线。
                                if (false && dlgInst == null && dlgFound.Length > 0)
                                {
                                    try
                                    {
                                        var srcGo = (castTo(dlgT3, dlgFound[0]) as UnityEngine.Component)?.gameObject;
                                        Note("Sub.mainLC", "fallback enter: srcGo=" + (srcGo == null ? "NULL" : "ok"));
                                        if (srcGo != null)
                                        {
                                            var cloneObj = UnityEngine.Object.Instantiate(srcGo);
                                            Note("Sub.mainLC", "fallback: instantiated " + (cloneObj == null ? "NULL" : "ok"));
                                            var cloneGo = cloneObj as UnityEngine.GameObject;
                                            if (cloneGo != null)
                                            {
                                                cloneGo.name = srcGo.name + "(inst)";
                                                cloneGo.SetActive(true);
                                                // 注意：TryCast 的目标是组件——GameObject 指针不能直接
                                                // TryCast 成 UISubscriptionPlanDialog（16:05 实测返回 null）
                                                var cloneComp = cloneGo.GetComponent(Il2CppType.From(dlgT3));
                                                var w = castTo(dlgT3, cloneComp);
                                                if (w != null) { dlgInst = w; pickedScene = "instantiated"; }
                                                else Note("Sub.mainLC", "fallback: clone GetComponent/castTo NULL");
                                            }
                                        }
                                    }
                                    catch (Exception ie) { Note("Sub.mainLC", "instantiate ERR " + ie.Message); }
                                }
                            }
                            Note("Sub.mainLC", candLog.ToString());
                            var dlgPtr = (dlgInst as Il2CppObjectBase)?.Pointer ?? IntPtr.Zero;
                            if (dlgPtr != IntPtr.Zero && presPtr != IntPtr.Zero)
                            {
                                System.Runtime.InteropServices.Marshal.WriteIntPtr(presPtr, 0x18, dlgPtr);
                                Note("Sub.mainLC", "plan dialog instance wired into presenter+0x18 (scene=" + pickedScene + ")");
                                ReparentCloneToMissionCanvas(dlgInst, "Sub.mainLC");
                            }
                            else Note("Sub.mainLC", "no scene instance — waiting for native Load → presenter+0x18 (asset excluded)");
                        }
                        else Note("Sub.mainLC", "presenter already has dialog instance");
                    }
                    // wallet：Domain.hc（静态属性，DomainHCRepository）→ Get() 返回 DomainHC（IWallet）
                    object wallet = null;
                    try
                    {
                        var domT = MetadataCache.TypeByName("Lily.Domain");
                        var sf = BF | System.Reflection.BindingFlags.Static;
                        var hcRepo = domT?.GetProperty("hc", sf)?.GetValue(null)
                            ?? domT?.GetMethod("get_hc", sf)?.Invoke(null, null);
                        if (hcRepo != null)
                            wallet = hcRepo.GetType().GetMethod("Get", Type.EmptyTypes)?.Invoke(hcRepo, null);
                        Note("Sub.mainLC", "wallet via Domain.hc: " + (wallet != null ? "OK" : "NULL"));
                    }
                    catch (Exception we2) { Note("Sub.mainLC", "wallet ERR " + we2.Message); }
                    // presenter 兜底：AddComponent 到新 GameObject
                    if (pres == null)
                    {
                        var presT = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter");
                        if (presT != null)
                        {
                            try
                            {
                                var go = new UnityEngine.GameObject("SubPresenterFb");
                                var mi = typeof(UnityEngine.GameObject).GetMethods()
                                    .FirstOrDefault(mm => mm.Name == "AddComponent" && mm.ContainsGenericParameters && mm.GetParameters().Length == 0);
                                pres = mi?.MakeGenericMethod(presT).Invoke(go, null);
                                Note("Sub.mainLC", "presenter fallback AddComponent → " + (pres != null ? "ok" : "NULL"));
                            }
                            catch (Exception fe) { Note("Sub.mainLC", "presenter fallback ERR " + fe.Message); }
                        }
                    }
                    Note("Sub.mainLC", "subSetup wire: wallet=" + (wallet != null) + " config=" + (config != null)
                        + " showcase=" + (showcase != null) + " subShowcase=" + (subShowcase != null)
                        + " presenter=" + (pres != null));
                    if (wallet == null || config == null || pres == null || showcase == null || subShowcase == null)
                        throw new InvalidOperationException("subscription state dependencies missing");
                    var selectedId = _passStatus.GetType().GetProperty("productId", BF)?.GetValue(_passStatus) as string;
                    if (string.IsNullOrEmpty(selectedId)) throw new InvalidOperationException("clicked subscription has no product ID");
                    var productList = subShowcase.GetType().GetProperty("allProductList", BF).GetValue(subShowcase);
                    if ((int)productList.GetType().GetProperty("Count").GetValue(productList) == 0)
                        PopulateSubscriptionRepoFromGamelib(subShowcase, "Sub.selection");
                    // The skipped main-state callback normally selects the product before Init (RVA 0x4270cf4).
                    subShowcase.GetType().GetProperty("selectedProductId", BF).SetValue(subShowcase, selectedId);
                    showcase.GetType().GetProperty("selectedProductId", BF).SetValue(showcase, string.Empty);
                    var selectedProduct = subShowcase.GetType().GetProperty("selectedProduct", BF).GetValue(subShowcase);
                    if (selectedProduct == null) throw new InvalidOperationException("selected subscription product missing from active repository: " + selectedId);
                    var resolvedId = selectedProduct.GetType().GetMethod("getProductId", Type.EmptyTypes).Invoke(selectedProduct, null) as string;
                    if (!string.Equals(resolvedId, selectedId, StringComparison.Ordinal))
                        throw new InvalidOperationException("selected subscription product ID mismatch");
                    Note("Sub.selection", "activeRepository=0x" + subPtr.ToInt64().ToString("X") + " product=" + selectedId + " resolved=matched");
                    var setupM = MethodByParams(subT, "Setup", 5);
                    object[] setupArgs = { wallet, config, pres, showcase, subShowcase };
                    var parameters = setupM.GetParameters();
                    for (int i = 0; i < setupArgs.Length; i++)
                        setupArgs[i] = castTo(parameters[i].ParameterType, setupArgs[i])
                            ?? throw new InvalidOperationException("subscription Setup argument " + i + " cannot be cast");
                    setupM.Invoke(targetBehaviour, setupArgs);
                    var onSelectItem = __instance.GetType().GetProperty("onSelectItem", BF)?.GetValue(__instance)
                        ?? throw new InvalidOperationException("native subscription selection callback missing");
                    // This callback initializes the subscription, confirmation and purchase states together (RVA 0x42777f0).
                    MethodByParams(onSelectItem.GetType(), "Invoke", 1).Invoke(onSelectItem, new object[] { setupArgs[4] });
                    var presenterType = MetadataCache.TypeByName("Lily.UIHcShopSubscriptionPresenter");
                    var concretePresenter = castTo(presenterType, pres);
                    var nativeData = presenterType.GetProperty("data", BF)?.GetValue(concretePresenter);
                    if (nativeData == null) throw new InvalidOperationException("native Init did not supply presenter Data");
                    foreach (var callback in new[] { "transitionItemDetail", "transitionReturn", "transitionLaw", "transitionInformation", "onSelectSubscriptionItemDetail" })
                        if (nativeData.GetType().GetProperty(callback, BF)?.GetValue(nativeData) == null)
                            throw new InvalidOperationException("native Init callback missing: " + callback);
                    var initializedId = subShowcase.GetType().GetProperty("selectedProductId", BF)?.GetValue(subShowcase) as string;
                    if (!string.Equals(initializedId, selectedId, StringComparison.Ordinal))
                        throw new InvalidOperationException("native Init changed selected subscription product");
                    _subData = nativeData;
                    _earlyPresenter = pres;
                    _nativeSubscriptionPresenter = concretePresenter;
                    _nativeSubscriptionState = targetBehaviour;
                    _nativeSubscriptionProductId = selectedId;
                    _pendingFsm = fsm;
                    _pendingTarget = target;
                    _pendingAt = DateTime.UtcNow;
                    Note("Sub.entity", "native Setup+Init ready: product=" + selectedId + " callbacks=5 target=" + target.name);
                }
                catch (Exception ex2) { Note("Sub.mainLC", "subSetup ERR " + ex2.Message); }
                _passStatus = null;
                return false; // 跳过原生 OnLoadComplete
            }
            catch (Exception e) { Note("Sub.mainLC", "ERR " + e.Message); return true; }
        }

        // ---- 订阅入口门控 native patch（build 2.0.44 / interop 1a63d373af6fc407）----
        // ildump 反汇编实证（未加壳 GameAssembly.dll）：
        //   MonthlyMissionTopState::OnPressedPass  RVA 0xfb3b30
        //   +0x10F: CALL rel32 → 0x684340（IL2CPP 常量共享桩：MOV AL,1; RET）
        //   TEST AL,AL 恒真 → 恒走 INFORMATION 弹窗分支；
        //   AL=false 落空路径才是正常流程（onSelectSubscription 回调 + Transition(hcShowStateLink)）。
        // 处理：调用现场 5 字节改写为 xor eax,eax + nop×3。改写前逐字节校验
        // （E8 + rel 指向共享桩 + 桩体 B0 01 C3），任一不匹配则放弃 patch（fail-safe）。
        private const int SUB_PASS_METHOD_RVA = 0xfb3b30;
        private const int SUB_PASS_CALL_OFF = 0x10F;
        private const int SUB_PASS_STUB_RVA = 0x684340;

        [System.Runtime.InteropServices.DllImport("kernel32", CharSet = System.Runtime.InteropServices.CharSet.Ansi, SetLastError = true)]
        private static extern IntPtr GetModuleHandleA(string name);
        [System.Runtime.InteropServices.DllImport("kernel32", SetLastError = true)]
        private static extern bool VirtualProtect(IntPtr addr, UIntPtr size, uint newProt, out uint oldProt);

        private static byte[] _gateOrig;      // 调用现场原始 5 字节
        private static bool _gatePatched;     // 当前是否处于临时改写状态

        private static IntPtr GateSite()
        {
            var hMod = GetModuleHandleA("GameAssembly.dll");
            if (hMod == IntPtr.Zero) return IntPtr.Zero;
            var site = hMod + SUB_PASS_METHOD_RVA + SUB_PASS_CALL_OFF;
            var stub = hMod + SUB_PASS_STUB_RVA;
            var siteBytes = new byte[5];
            System.Runtime.InteropServices.Marshal.Copy(site, siteBytes, 0, 5);
            var stubBytes = new byte[3];
            System.Runtime.InteropServices.Marshal.Copy(stub, stubBytes, 0, 3);
            if (siteBytes[0] != 0xE8) return IntPtr.Zero;
            var rel = BitConverter.ToInt32(siteBytes, 1);
            if ((long)site.ToInt64() + 5 + rel != stub.ToInt64()) return IntPtr.Zero;
            if (stubBytes[0] != 0xB0 || stubBytes[1] != 0x01 || stubBytes[2] != 0xC3) return IntPtr.Zero;
            return site;
        }

        // 订阅上下文时临时改写调用现场（xor eax,eax），调用后立即还原——
        // OnPressedPass 也被标题界面等其它入口使用，全局补丁会破坏启动流程
        private static void GatePatchApply()
        {
            try
            {
                if (_gatePatched) return;
                var site = GateSite();
                if (site == IntPtr.Zero) { Note("Sub.patch", "apply skip: site mismatch"); return; }
                if (_gateOrig == null)
                {
                    _gateOrig = new byte[5];
                    System.Runtime.InteropServices.Marshal.Copy(site, _gateOrig, 0, 5);
                }
                if (!VirtualProtect(site, (UIntPtr)5, 0x40, out var old))
                { Note("Sub.patch", "apply: VirtualProtect failed"); return; }
                System.Runtime.InteropServices.Marshal.Copy(new byte[] { 0x31, 0xC0, 0x90, 0x90, 0x90 }, 0, site, 5);
                VirtualProtect(site, (UIntPtr)5, old, out _);
                _gatePatched = true;
            }
            catch (Exception e) { Note("Sub.patch", "apply ERR " + e.Message); }
        }

        private static void GatePatchRestore()
        {
            try
            {
                if (!_gatePatched || _gateOrig == null) return;
                var site = GateSite();
                if (site == IntPtr.Zero) { _gatePatched = false; return; }
                if (!VirtualProtect(site, (UIntPtr)5, 0x40, out var old))
                { Note("Sub.patch", "restore: VirtualProtect failed"); return; }
                System.Runtime.InteropServices.Marshal.Copy(_gateOrig, 0, site, 5);
                VirtualProtect(site, (UIntPtr)5, old, out _);
                _gatePatched = false;
                Note("Sub.patch", "gate restored to original");
            }
            catch (Exception e) { Note("Sub.patch", "restore ERR " + e.Message); }
        }

        private static void InvokeCallback(object cb, params object[] args)
        {
            if (cb == null) return;
            if (cb is Delegate del) { del.DynamicInvoke(args); return; }
            cb.GetType().GetMethod("Invoke", BF)?.Invoke(cb, args);
        }

        private static string ShortMsg(string body)
        {
            if (string.IsNullOrEmpty(body)) return "purchase failed";
            try
            {
                using var doc = JsonDocument.Parse(body);
                if (doc.RootElement.TryGetProperty("error", out var err) && err.ValueKind == JsonValueKind.String)
                    return err.GetString();
            }
            catch { }
            return body.Length > 80 ? body.Substring(0, 80) : body;
        }

        // ---- 诊断：倒计时格式化入参与返回值（已定位分支，仅保留备查） ----

        // Exchange schedules have their own snapshot. No suffix-wide release
        // opening and no persistent changes to native release fields are used.
        private static class ExchangeGate
        {
            private sealed class ScopeState
            {
                internal readonly ExchangeSchedule Schedule;
                internal readonly ExchangeSchedule Stale;
                internal readonly long CheckedAt;
                internal ScopeState(ExchangeSchedule schedule, long checkedAt)
                { Schedule = schedule; Stale = schedule.WithoutOverrides(true); CheckedAt = checkedAt; }
                internal double Age => CheckedAt == 0 ? double.MaxValue :
                    (System.Diagnostics.Stopwatch.GetTimestamp() - CheckedAt) / (double)System.Diagnostics.Stopwatch.Frequency;
                internal ExchangeSchedule Current => Age <= _exchangeScopeFreshSeconds ? Schedule : Stale;
                internal long Now => ServerClockGate.TryUnix(out var now) ? now : Schedule.ServerNow > 0 ? Schedule.ServerNow + (long)Age :
                    DateTimeOffset.UtcNow.ToUnixTimeSeconds();
            }

            private sealed class LabelMembers
            {
                internal PropertyInfo Label, Master;
                internal FieldInfo LabelField, MasterField;
            }
            private static readonly ConcurrentDictionary<Type, LabelMembers> _labelMembers = new ConcurrentDictionary<Type, LabelMembers>();
            private static readonly ConcurrentDictionary<string, byte> _repoErrors = new ConcurrentDictionary<string, byte>();
            private static ScopeState _state = new ScopeState(ExchangeSchedule.Empty, 0);
            private static string _lastSignature;
            private static string _lastError;
            private static ExchangeShopTopState _lastView;
            private static string _viewSignature;
            private static long _nextViewTick;
            private static bool _diagnosticPending;
            private static string _runtimeSignature;
            private static long _nextRuntimeHeartbeat;
            private static readonly Dictionary<string, string> _seasonNames = new Dictionary<string, string>(StringComparer.Ordinal);
            private static readonly Dictionary<string, string> _itemLogSignatures = new Dictionary<string, string>(StringComparer.Ordinal);
            private static readonly Lazy<PropertyInfo> _itemSortMember = new Lazy<PropertyInfo>(() =>
                typeof(Lily.DomainShop).GetNestedTypes(BindingFlags.Public | BindingFlags.NonPublic)
                    .SelectMany(type => type.GetProperties(BindingFlags.Public | BindingFlags.NonPublic | BindingFlags.Static))
                    .SingleOrDefault(property => property.PropertyType == typeof(Il2CppSystem.Comparison<Lily.DomainShopItem>)));

            internal static void ClearScope()
            {
                Volatile.Write(ref _state, new ScopeState(ExchangeSchedule.Empty, 0));
                _lastSignature = null;
                _lastError = null;
                _lastView = null;
                _viewSignature = null;
            }

            internal static void FetchScope()
            {
                if (_http == null) { ClearScope(); return; }
                try
                {
                    long started = System.Diagnostics.Stopwatch.GetTimestamp();
                    var json = _http.GetStringAsync(_exchangeUrl).GetAwaiter().GetResult();
                    var schedule = ExchangeSchedule.Parse(json);
                    Volatile.Write(ref _state, new ScopeState(schedule, started));
                    _lastError = null;
                    if (_lastSignature != schedule.Signature)
                    {
                        _lastSignature = schedule.Signature;
                        Log.LogInfo("[ExchangeGate] 独立排期已同步，手动调整 " + schedule.ManualCount + " 项");
                    }
                }
                catch (Exception e)
                {
                    var previous = Volatile.Read(ref _state);
                    Volatile.Write(ref _state, new ScopeState(previous.Schedule.WithoutOverrides(false), previous.CheckedAt));
                    var error = e.GetType().Name + ": " + e.Message;
                    if (_lastSignature != null || _lastError != error)
                        Log.LogWarning("[ExchangeGate] 排期读取失败，已撤销手动覆盖: " + e.GetType().Name + ": " + e.Message);
                    _lastError = error;
                    _lastSignature = null;
                }
            }

            internal static void Install()
            {
                Hook("Lily.DomainShop", "IsOpened", nameof(ShopOpenedPostfix));
                Hook("Lily.DomainShop", "GetCloseAt", nameof(ShopClosePostfix));
                Hook("Lily.DomainLimitedExchangeShop", "IsOpened", nameof(ShopOpenedPostfix));
                Hook("Lily.DomainLimitedExchangeShop", "IsInActivePeriod", nameof(ShopOpenedPostfix));
                Hook("Lily.DomainLimitedExchangeShop", "get_isDisplayed", nameof(ShopDisplayedPostfix));
                Hook("Lily.DomainLimitedExchangeShop", "IsExpired", nameof(ShopExpiredPostfix));
                Hook("Lily.DomainLimitedExchangeShop", "GetClosedAt", nameof(ShopClosePostfix));
                Hook("Lily.DomainLimitedExchangeShop", "GetRemainingTime", nameof(ShopRemainingPostfix));
                Hook("Lily.DomainShopItem", "IsOpened", nameof(ItemOpenedPostfix));
                Hook("Lily.DomainShopItem", "GetRemindTime", nameof(ItemRemainingPostfix));
                Hook("Lily.DomainShop", "get_shopItemList", nameof(ItemListPostfix));
                Hook("Lily.DomainLimitedExchangeRepository", "FindAllActiveShop", nameof(LimitedListPostfix));
                Hook("Lily.DomainShopRepository", "FindAllExchangeShop", nameof(RegularListPostfix));
                Hook("Lily.DomainSeason", "IsInExchangeablePeriod", nameof(SeasonExchangePostfix));
                Hook("Lily.DomainSeason", "GetExchangeablePeriodCloseAt", nameof(SeasonClosePostfix));
                Hook("Lily.ExchangeShopTopState", "Init", nameof(MenuInitPostfix));
                Hook("Lily.ExchangeShopTopState", "InitializeUI", nameof(MenuUIPostfix));
                Hook("Lily.ExchangeShopTopState", "CreateCategoryItemEntities", nameof(CategoryEntitiesPostfix));
                Hook("Lily.ExchangeShopTopState", "GetRemindTime", nameof(MenuRemainingPostfix));
                // get_openAt is an IL2CPP shared field accessor: the current
                // client folds hundreds of unrelated pointer/integer getters
                // onto its native address. Detouring it corrupts those callers.
                // Shop/limited-shop methods and exact release verdicts implement
                // the independent time window without this global accessor.
            }

            private static void Hook(string typeName, string methodName, string postfix)
            {
                try
                {
                    var type = MetadataCache.TypeByName(typeName);
                    var target = type == null ? null : AccessTools.Method(type, methodName);
                    if (target == null) { Log.LogWarning("[ExchangeGate] 未找到方法 " + typeName + "." + methodName); return; }
                    _hm.Patch(target, postfix: new HarmonyMethod(typeof(ExchangeGate).GetMethod(postfix, BindingFlags.NonPublic | BindingFlags.Static)));
                    Log.LogInfo("[ExchangeGate] 已挂钩 " + typeName + "." + methodName);
                }
                catch (Exception e) { Log.LogWarning("[ExchangeGate] 挂钩失败 " + methodName + ": " + e.Message); }
            }

            private static string LabelOf(object instance, int depth = 0)
            {
                if (instance == null || depth > 1) return null;
                try
                {
                    var members = _labelMembers.GetOrAdd(instance.GetType(), type => new LabelMembers
                    {
                        Label = type.GetProperty("label", BF), LabelField = type.GetField("label", BF),
                        Master = type.GetProperty("master", BF), MasterField = type.GetField("master", BF)
                    });
                    var label = (members.Label?.GetValue(instance) ?? members.LabelField?.GetValue(instance)) as string;
                    if (!string.IsNullOrEmpty(label)) return label;
                    return LabelOf(members.Master?.GetValue(instance) ?? members.MasterField?.GetValue(instance), depth + 1);
                }
                catch { return null; }
            }

            private static bool Blocked(object instance)
            {
                try
                {
                    var shop = instance as Lily.DomainShop;
                    if (shop == null && instance is Lily.DomainLimitedExchangeShop limited) shop = limited.shop;
                    return shop?.GetOrNullBlocker()?.IsBlocking(false) == true;
                }
                catch { return true; }
            }

            private static void ShopOpenedPostfix(object __instance, ref bool __result)
            {
                var state = Volatile.Read(ref _state);
                if (state.Current.TryShop(LabelOf(__instance), state.Now, out var open))
                    __result = open && !Blocked(__instance);
            }

            private static void ShopDisplayedPostfix(object __instance, ref bool __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ShopRule(LabelOf(__instance));
                if (rule == null) return;
                bool open = rule.IsOpen(state.Now) && !Blocked(__instance);
                if (rule.Mode != "auto" || !open) __result = open;
            }

            private static void ShopExpiredPostfix(object __instance, ref bool __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ShopRule(LabelOf(__instance));
                if (rule != null) __result = rule.IsClosed(state.Now);
            }

            private static void ShopClosePostfix(object __instance, ref long __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ShopRule(LabelOf(__instance));
                if (rule != null) __result = rule.CloseForDisplay(state.Now);
            }

            private static int Remaining(ExchangeSchedule.Rule rule, long now)
            {
                if (!rule.IsOpen(now)) return 0;
                return !rule.HasClose ? int.MaxValue : (int)Math.Min(int.MaxValue, Math.Max(0L, rule.Close - now + 1));
            }

            private static void ShopRemainingPostfix(object __instance, ref int __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ShopRule(LabelOf(__instance));
                if (rule != null) __result = Remaining(rule, state.Now);
            }

            private static void ItemOpenedPostfix(object __instance, ref bool __result)
            {
                var state = Volatile.Read(ref _state);
                if (state.Current.TryItem(LabelOf(__instance), state.Now, out var open)) __result = open;
            }

            private static void ItemRemainingPostfix(object __instance, ref int __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ActiveItemRule(LabelOf(__instance), state.Now);
                if (rule != null) __result = Remaining(rule, state.Now);
            }

            private static void ItemListPostfix(Lily.DomainShop __instance,
                ref Il2CppSystem.Collections.Generic.List<Lily.DomainShopItem> __result)
            {
                try
                {
                    var state = Volatile.Read(ref _state);
                    var schedule = state.Current;
                    string label = __instance.label;
                    var rule = schedule.ShopRule(label);
                    if (rule == null || rule.Mode == "auto") return;
                    // Native get_shopItemList calls DomainReleaseRepository.IsOpened
                    // directly, so DomainShopItem.IsOpened cannot restore these rows.
                    // Resolve the exact owner's master items from the native cache;
                    // retaining those objects also retains every purchase counter.
                    var raw = schedule.ItemLabelsForShop(label).Select(item => Lily.Domain.shopItem.GetOrNull(item));
                    if (!ExchangeView.TryBuildItems(schedule, label, state.Now, Blocked(__instance), raw,
                        item => item.label, item => item.isVisible, item => item.priority, item => item.id, out var items)) return;
                    var replacement = new Il2CppSystem.Collections.Generic.List<Lily.DomainShopItem>();
                    foreach (var item in items) replacement.Add(item);
                    // The native getter has already initialised this comparison.
                    // It sorts sold-out/condition-dependent rows as well as priority.
                    var comparison = _itemSortMember.Value?.GetValue(null) as Il2CppSystem.Comparison<Lily.DomainShopItem>;
                    if (comparison != null) replacement.Sort(comparison);
                    __result = replacement;
                    var signature = rule.Mode + ":" + rule.Open + ":" + rule.Close + ":" + string.Join(",", items.Select(item => item.label));
                    if (!_itemLogSignatures.TryGetValue(label, out var previous) || previous != signature)
                    {
                        _itemLogSignatures[label] = signature;
                        Log.LogInfo("[ExchangeGate] 商品列表已同步 " + label + ": " + items.Length + " 件");
                    }
                }
                catch (Exception e) { ViewError("items", e); }
            }

            private static void SeasonExchangePostfix(Lily.DomainSeason __instance, ref bool __result)
            {
                var state = Volatile.Read(ref _state);
                if (state.Current.TryShop(__instance.shopLabel, state.Now, out var open))
                    __result = open && !Blocked(__instance.shop);
            }

            private static void SeasonClosePostfix(Lily.DomainSeason __instance, ref long __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ShopRule(__instance.shopLabel);
                if (rule != null) __result = rule.CloseForDisplay(state.Now);
            }

            private static void MenuRemainingPostfix(IDomainShopPresenter shop, ref Il2CppSystem.TimeSpan __result)
            {
                var state = Volatile.Read(ref _state);
                var rule = shop == null ? null : state.Current.ShopRule(shop.shop?.label);
                if (rule == null) return;
                __result = Il2CppSystem.TimeSpan.FromSeconds(Remaining(rule, state.Now));
            }

            private static IDomainShopPresenter KeepPresenter(IDomainShopPresenter presenter, ExchangeSchedule schedule, long now)
            {
                if (presenter == null) return null;
                var multi = presenter.TryCast<DomainMultiShopPresenter>();
                if (multi != null)
                {
                    var kept = new Il2CppSystem.Collections.Generic.List<Lily.DomainShop>();
                    foreach (var shop in multi.shopList)
                        if (!schedule.TryShop(shop.label, now, out var open) || (open && !Blocked(shop))) kept.Add(shop);
                    if (kept.Count == 0) return null;
                    return kept.Count == multi.shopList.Count ? presenter :
                        new DomainMultiShopPresenter(kept).Cast<IDomainShopPresenter>();
                }
                var single = presenter.shop;
                return single != null && schedule.TryShop(single.label, now, out var available) && (!available || Blocked(single))
                    ? null : presenter;
            }

            private static void MenuInitPostfix(ExchangeShopTopState __instance)
            {
                _lastView = __instance;
                try
                {
                    var state = Volatile.Read(ref _state);
                    var schedule = state.Current;
                    long now = state.Now;
                    var original = __instance.categoryShopListList;
                    if (!schedule.HasCatalogue || original == null) return;
                    // An unrecognised future master retains the native season UI.
                    foreach (var season in __instance.seasonList)
                        if (!schedule.IsSeasonShop(season.shopLabel)) return;
                    // The native current/previous-season menu cannot resolve an
                    // older requested season and falls back before this postfix.
                    string selected = __instance.data?.shopLabel;
                    if (string.IsNullOrEmpty(selected)) selected = __instance.currentShop?.shop?.label;
                    var groups = new List<IDomainShopPresenter[]>();
                    foreach (var group in original)
                    {
                        var kept = new List<IDomainShopPresenter>();
                        foreach (var presenter in group)
                        {
                            var value = KeepPresenter(presenter, schedule, now);
                            if (value != null) kept.Add(value);
                        }
                        groups.Add(kept.ToArray());
                    }
                    var seasons = new List<Lily.DomainSeason>();
                    foreach (var season in Lily.Domain.season.domainCache.Values)
                    {
                        if (schedule.IsSeasonShop(season.shopLabel) && schedule.TryShop(season.shopLabel, now, out var open) &&
                            open && !Blocked(season.shop)) seasons.Add(season);
                    }
                    _seasonNames.Clear();
                    foreach (var season in seasons)
                    {
                        string title = season.seasonTitle?.Split('\n').LastOrDefault()?.Trim();
                        _seasonNames[season.shopLabel] = season.shop.name + (string.IsNullOrEmpty(title) ? "" : "（" + title + "）");
                    }
                    var seasonPresenters = seasons.OrderByDescending(season => season.shop.id)
                        .Select(season => new DomainShopPresenter(season.shop).Cast<IDomainShopPresenter>());
                    var merged = ExchangeView.ReplaceSeasonGroups(groups, seasonPresenters,
                        presenter => schedule.IsSeasonShop(presenter.shop?.label), presenter => presenter.shop.priority);
                    if (merged.Length == 0) return;
                    var replacement = new Il2CppSystem.Collections.Generic.List<Il2CppSystem.Collections.Generic.List<IDomainShopPresenter>>();
                    var selection = ExchangeView.SelectCategory(merged, selected, (presenter, label) => presenter.ContainsShop(label));
                    for (int i = 0; i < merged.Length; i++)
                    {
                        var group = new Il2CppSystem.Collections.Generic.List<IDomainShopPresenter>();
                        for (int j = 0; j < merged[i].Length; j++)
                        {
                            var presenter = merged[i][j];
                            group.Add(presenter);
                        }
                        replacement.Add(group);
                    }
                    __instance.categoryShopListList = replacement;
                    // A singleton category needs no current/previous-season tab.
                    // Emptying this UI-only list also makes native time formatting
                    // use the shop window instead of the season's combat window.
                    __instance.seasonList = new Il2CppSystem.Collections.Generic.List<Lily.DomainSeason>();
                    __instance.categoryIndex = selection.Category;
                    __instance.tabIndex = selection.Tab;
                    _viewSignature = schedule.MenuSignature(now);
                    _diagnosticPending = true;
                    Log.LogInfo("[ExchangeGate] 季度交换所菜单已同步: " + string.Join(", ", seasons.Select(season => season.shopLabel)));
                }
                catch (Exception e) { ViewError("menu", e); }
            }

            private static void MenuUIPostfix(ExchangeShopTopState __instance)
            {
                _lastView = __instance;
                _diagnosticPending = true;
            }

            private static void CategoryEntitiesPostfix(ExchangeShopTopState __instance,
                Il2CppInterop.Runtime.InteropTypes.Arrays.Il2CppReferenceArray<XIUIExchangeShopCategoryItem.Entity> __result)
            {
                try
                {
                    if (__result == null || __instance.categoryShopListList == null) return;
                    for (int i = 0; i < Math.Min(__result.Length, __instance.categoryShopListList.Count); i++)
                    {
                        var group = __instance.categoryShopListList[i];
                        if (group.Count == 1 && _seasonNames.TryGetValue(group[0].shop.label, out var name)) __result[i].shopName = name;
                    }
                    _diagnosticPending = true;
                }
                catch (Exception e) { ViewError("categories", e); }
            }

            internal static void TickView()
            {
                long tick = System.Diagnostics.Stopwatch.GetTimestamp();
                if (tick < _nextViewTick) return;
                _nextViewTick = tick + System.Diagnostics.Stopwatch.Frequency;
                var view = _lastView;
                if (view == null || view.uiInstance == null) return;
                try
                {
                    var current = view.stateMachine?.currentState;
                    bool active = current != null && current.Pointer == view.state.Pointer && view.uiInstance.gameObject.activeInHierarchy;
                    var state = Volatile.Read(ref _state);
                    string signature = state.Current.MenuSignature(state.Now);
                    // Unity retains the Coroutine handle after MoveNext ends.
                    // Only a live, unfinished Lua script is a running tutorial.
                    var script = view.playingScript;
                    bool tutorial = ExchangeView.TutorialBlocksRefresh(script != null, script != null && script._finalized);
                    int listFrame = view.uiInstance.entity?.listFrame ?? -1;
                    bool canRefresh = ExchangeView.CanRefresh(active, listFrame, tutorial);
                    WriteRuntimeStatus(view, active, listFrame, tutorial, _viewSignature != signature, canRefresh, tick);
                    if (!active) return;
                    if (_viewSignature != signature)
                    {
                        // SelectProduct is keyboard/mouse focus on the product
                        // list; clicking any category enters it. The active FSM
                        // and actual style-selection frame protect purchases.
                        if (!canRefresh) return;
                        var focusMode = view.uiInstance._mode;
                        string selected = view.currentShop?.shop?.label;
                        string previousSignature = _viewSignature;
                        var previousCategories = view.categoryShopListList;
                        var previousSeasons = view.seasonList;
                        var previousData = view.data;
                        int previousCategoryIndex = view.categoryIndex, previousTabIndex = view.tabIndex;
                        try
                        {
                            // Native Init appends to these existing lists. A
                            // refresh reuses the state without the usual entry
                            // lifecycle, so give Init fresh UI collections.
                            view.categoryShopListList = new Il2CppSystem.Collections.Generic.List<Il2CppSystem.Collections.Generic.List<IDomainShopPresenter>>();
                            view.seasonList = new Il2CppSystem.Collections.Generic.List<Lily.DomainSeason>();
                            view.Init(new ExchangeShopTopState.UIExchangeShopData { shopLabel = selected });
                            view.uiInstance.Set(view.CreateShopEntity());
                            view.uiInstance.SetMode(focusMode);
                            view.uiInstance.RefreshShopItemListTransform();
                            view.uiInstance.UpdateFocusObject();
                        }
                        catch
                        {
                            view.categoryShopListList = previousCategories;
                            view.seasonList = previousSeasons;
                            view.data = previousData;
                            view.categoryIndex = previousCategoryIndex;
                            view.tabIndex = previousTabIndex;
                            _viewSignature = previousSignature;
                            throw;
                        }
                        _viewSignature = signature;
                        _diagnosticPending = true;
                        Log.LogInfo("[ExchangeGate] 后台排期变化，已刷新当前交换所页面");
                    }
                    if (_diagnosticPending)
                    {
                        WriteViewSnapshot(view, state);
                        _diagnosticPending = false;
                    }
                }
                catch (Exception e) { ViewError("refresh", e); }
            }

            private static void WriteViewSnapshot(ExchangeShopTopState view, ScopeState state)
            {
                var shops = new List<object>();
                var visibleLabels = new List<string>();
                foreach (var group in view.categoryShopListList)
                    foreach (var presenter in group)
                    {
                        string label = presenter.shop.label;
                        visibleLabels.Add(label);
                        var rule = state.Current.ShopRule(label);
                        if (rule == null || rule.Mode == "auto") continue;
                        var goods = presenter.shopItemList;
                        var rows = new List<object>();
                        foreach (var item in goods)
                            rows.Add(new { label = item.label, price = item.price, purchasedCount = item.purchasedCount,
                                stock = item.restStockCount, enabled = item.isEnabled });
                        shops.Add(new { label, itemCount = goods.Count, items = rows });
                    }
                var entity = view.uiInstance.entity;
                var snapshot = new { pluginVersion = "3.5.1", checkedAt = DateTimeOffset.Now,
                    serverNowUnix = state.Now, manualCount = state.Current.ManualCount,
                    visibleLabels, categories = entity.categoryScrollView.Select(category => category.shopName).ToArray(),
                    selectedShop = view.currentShop?.shop?.label,
                    visibleProductCount = entity.shopItemScrollView?.Length ?? 0, shops };
                File.WriteAllText(Path.Combine(Paths.BepInExRootPath, "exchange-view.json"),
                    JsonSerializer.Serialize(snapshot, new JsonSerializerOptions { WriteIndented = true }), new UTF8Encoding(false));
                Log.LogInfo("[ExchangeGate] 已记录真实交换所界面与商品: " + shops.Count + " 项手动排期");
            }

            private static void WriteRuntimeStatus(ExchangeShopTopState view, bool active, int listFrame,
                bool tutorial, bool pending, bool canRefresh, long tick)
            {
                bool focused = UnityEngine.Application.isFocused;
                bool background = UnityEngine.Application.runInBackground;
                string signature = active + ":" + listFrame + ":" + tutorial + ":" + pending + ":" + focused + ":" + view.uiInstance._mode;
                if (_runtimeSignature == signature && tick < _nextRuntimeHeartbeat) return;
                _runtimeSignature = signature;
                _nextRuntimeHeartbeat = tick + 5 * System.Diagnostics.Stopwatch.Frequency;
                var script = view.playingScript;
                var status = new { pluginVersion = "3.5.1", checkedAt = DateTimeOffset.Now,
                    viewActive = active, applicationFocused = focused, runInBackground = background,
                    focusMode = view.uiInstance._mode.ToString(), listFrame, tutorialRunning = tutorial,
                    tutorialHandlePresent = view.tutorialRoutine != null, tutorialScriptPresent = script != null,
                    tutorialScriptFinalized = script != null && script._finalized,
                    refreshPending = pending, canRefresh };
                File.WriteAllText(Path.Combine(Paths.BepInExRootPath, "exchange-runtime.json"),
                    JsonSerializer.Serialize(status, new JsonSerializerOptions { WriteIndented = true }), new UTF8Encoding(false));
            }

            private static void ViewError(string operation, Exception error)
            {
                var actual = error.InnerException ?? error;
                if (_repoErrors.TryAdd(operation + ":" + actual.Message, 0))
                    Log.LogWarning("[ExchangeGate] 界面同步失败 " + operation + ": " + actual.GetType().Name + ": " + actual.Message);
            }

            internal static bool TryReleaseOpen(string label, out bool open)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ReleaseRule(label);
                open = rule != null && rule.IsOpen(state.Now);
                return rule != null;
            }

            internal static bool TryReleaseClosed(string label, out bool closed)
            {
                var state = Volatile.Read(ref _state);
                var rule = state.Current.ReleaseRule(label);
                closed = rule != null && rule.IsClosed(state.Now);
                return rule != null;
            }

            private static void LimitedListPostfix(object __instance, object __result) => PatchList(__instance, __result, true);
            private static void RegularListPostfix(object __instance, object __result) => PatchList(__instance, __result, false);

            private static void PatchList(object repository, object list, bool limited)
            {
                if (repository == null || list == null) return;
                try
                {
                    var state = Volatile.Read(ref _state);
                    var schedule = state.Current;
                    long now = state.Now;
                    var type = list.GetType();
                    var count = type.GetProperty("Count");
                    var item = type.GetProperty("Item");
                    var remove = type.GetMethod("RemoveAt", new[] { typeof(int) });
                    var add = type.GetMethods().FirstOrDefault(method => method.Name == "Add" && method.GetParameters().Length == 1);
                    var get = repository.GetType().GetMethod("Get", new[] { typeof(string) });
                    if (count == null || item == null || remove == null) return;
                    var present = new HashSet<string>(StringComparer.Ordinal);
                    for (int i = (int)count.GetValue(list) - 1; i >= 0; i--)
                    {
                        var entry = item.GetValue(list, new object[] { i });
                        var label = LabelOf(entry);
                        if (schedule.TryShop(label, now, out var open) && (!open || Blocked(entry)))
                            remove.Invoke(list, new object[] { i });
                        else if (label != null) present.Add(label);
                    }
                    if (add == null || get == null) return;
                    foreach (var label in limited ? schedule.LimitedMenuLabels : schedule.RegularMenuLabels)
                    {
                        if (present.Contains(label) || !schedule.TryShop(label, now, out var open) || !open) continue;
                        var entry = get.Invoke(repository, new object[] { label });
                        if (entry == null || Blocked(entry)) continue;
                        add.Invoke(list, new[] { entry });
                        present.Add(label);
                    }
                }
                catch (Exception e)
                {
                    if (_repoErrors.TryAdd(repository.GetType().Name, 0))
                        Log.LogWarning("[ExchangeGate] 交换所列表同步失败: " + e.GetType().Name + ": " + e.Message);
                }
            }
        }

        // ==================================================================
        // ---- EventGate 功能区（v3.0 并入：活动/积分挑战/遭遇战/
        //      恒星扫荡战线/异时层EX 的排期覆盖） ----
        // 作用域 = GET /api/admin/events 每行 override 非空的条目；与活动绑定
        // 的积分挑战由服务端下发继承覆盖；score 覆盖派生战斗/规则/奖励
        // 的 release.scoreattack_N* 强制放行集合（DomainRelease.IsOpened 放行）
        // 与 CanChallenge 放行（灰色入口来源）。仅时间闸门，其他挑战条件不动。
        // ==================================================================
        private static class ServerClockGate
        {
            private sealed class SavePacketStamp
            {
                public DateTimeOffset CreatedAt { get; }
                public string Trigger { get; }
                public long CalendarUnix { get; }
                public long SavedUnix { get; }
                public ulong? ClockRevision { get; }
                public long? OffsetSeconds { get; }

                internal SavePacketStamp(DateTimeOffset createdAt, string trigger, long calendarUnix, long savedUnix, ServerClockSample sample)
                {
                    CreatedAt = createdAt; Trigger = trigger; CalendarUnix = calendarUnix; SavedUnix = savedUnix;
                    ClockRevision = sample?.Revision; OffsetSeconds = sample?.OffsetSeconds;
                }
            }

            private static ServerClockSample _sample;
            private static string _error;
            private static int _fetchRunning;
            private static long _nextDiagnostic;
            private static ulong _appliedRevision = ulong.MaxValue;
            private static bool _saveBoundaryReady;
            private static long _savePacketsCreated;
            private static SavePacketStamp _lastSavePacket;

            private static bool MatchesLocalServer()
            {
                try
                {
                    var text = File.ReadAllText(Path.Combine(Paths.GameRootPath, "clientpatch", "clientpatch.toml"));
                    var match = Regex.Match(text, "(?m)^\\s*api_base\\s*=\\s*\"([^\"]+)\"");
                    return match.Success && Uri.TryCreate(match.Groups[1].Value, UriKind.Absolute, out var profile) &&
                        profile.IsLoopback && Uri.TryCreate(_clockUrl, UriKind.Absolute, out var clock) && clock.IsLoopback &&
                        profile.Scheme == clock.Scheme && profile.Authority == clock.Authority;
                }
                catch { return false; }
            }

            internal static bool FetchScope()
            {
                if (_http == null || !_installed || !MatchesLocalServer()) { ClearScope(); return false; }
                if (Interlocked.CompareExchange(ref _fetchRunning, 1, 0) != 0) return false;
                try
                {
                    var json = _http.GetStringAsync(_clockUrl).GetAwaiter().GetResult();
                    var sample = ServerClockSample.Parse(json, System.Diagnostics.Stopwatch.GetTimestamp());
                    var previous = Volatile.Read(ref _sample);
                    Volatile.Write(ref _sample, sample);
                    _error = null;
                    return previous == null || previous.Revision != sample.Revision;
                }
                catch (Exception e)
                {
                    string error = e.GetType().Name + ": " + e.Message;
                    if (_error != error) Log.LogWarning("[ServerClock] 时钟读取暂时失败，保留已同步的游戏时间: " + e.GetType().Name);
                    _error = error;
                    return false;
                }
                finally { Interlocked.Exchange(ref _fetchRunning, 0); }
            }

            internal static void ClearScope()
            {
                Volatile.Write(ref _sample, null);
                _appliedRevision = ulong.MaxValue;
            }

            internal static bool TryUnix(out long unix)
            {
                var sample = Volatile.Read(ref _sample);
                unix = 0;
                return _installed && _saveBoundaryReady && sample != null && sample.TryUnix(System.Diagnostics.Stopwatch.GetTimestamp(),
                    System.Diagnostics.Stopwatch.Frequency, out unix);
            }

            internal static void Install()
            {
                // addPushPackets serializes time into each NEW Packet before
                // it reaches the persistent queue. Never re-date loaded/retried
                // packets, or change the native fixed-time scope of their deltas.
                _saveBoundaryReady = Hook("DeltaComm.DeltaCommController", "addPushPackets", nameof(SavePacketPrefix), true);
                if (!_saveBoundaryReady)
                {
                    Log.LogError("[ServerClock] 存档计时保护未安装，暂停客户端日历调整");
                    return;
                }
                Hook("Lily.DomainTimeRepository", "UnixTimeNow", nameof(UnixTimePostfix));
                Hook("Lily.DomainTimeRepository", "ServerTime", nameof(ServerTimePostfix));
            }

            private static bool Hook(string typeName, string methodName, string patchName, bool prefix = false)
            {
                try
                {
                    var type = MetadataCache.TypeByName(typeName);
                    var target = type == null ? null : AccessTools.Method(type, methodName);
                    if (target == null) { Log.LogWarning("[ServerClock] 未找到方法 " + typeName + "." + methodName); return false; }
                    if (prefix)
                    {
                        var parameters = target.GetParameters();
                        if (parameters.Length != 6 || parameters[2].ParameterType != typeof(long))
                            throw new InvalidOperationException("Unexpected save packet creation signature");
                    }
                    var patch = new HarmonyMethod(typeof(ServerClockGate).GetMethod(patchName, BindingFlags.NonPublic | BindingFlags.Static));
                    _hm.Patch(target, prefix: prefix ? patch : null, postfix: prefix ? null : patch);
                    Log.LogInfo("[ServerClock] 已挂钩 " + typeName + "." + methodName);
                    return true;
                }
                catch (Exception e) { Log.LogWarning("[ServerClock] 挂钩失败 " + methodName + ": " + e.GetType().Name); return false; }
            }

            private static void SavePacketPrefix(string __1, ref long __2)
            {
                if (!_installed || !MatchesLocalServer()) return;
                // The matched loopback server shares this machine's real clock.
                // Only Packet.time is replaced; progress dates in the already
                // serialized deltas keep the adjustable game calendar.
                var createdAt = DateTimeOffset.UtcNow;
                long calendarUnix = __2;
                __2 = createdAt.ToUnixTimeSeconds();
                Volatile.Write(ref _lastSavePacket, new SavePacketStamp(createdAt, __1, calendarUnix, __2, Volatile.Read(ref _sample)));
                Interlocked.Increment(ref _savePacketsCreated);
            }

            private static void UnixTimePostfix(ref long __result)
            {
                // Native fixed-time scopes pin a transaction/battle to its own
                // timestamp. The adjustable calendar must not replace them.
                if (Lily.DomainTimeRepository.threadFixedUnixTime <= 0 && TryUnix(out var now)) __result = now;
            }

            private static void ServerTimePostfix(ref Il2CppSystem.DateTime __result)
            {
                if (Lily.DomainTimeRepository.threadFixedUnixTime <= 0 && TryUnix(out var now))
                    __result = Il2CppSystem.DateTimeOffset.FromUnixTimeSeconds(now).UtcDateTime;
            }

            internal static void Tick()
            {
                long tick = System.Diagnostics.Stopwatch.GetTimestamp();
                if (tick < _nextDiagnostic) return;
                _nextDiagnostic = tick + System.Diagnostics.Stopwatch.Frequency;
                var sample = Volatile.Read(ref _sample);
                if (sample == null || !TryUnix(out var now)) return;
                try
                {
                    var time = Lily.Domain.time;
                    if (time == null) return;
                    long fixedUnix = Lily.DomainTimeRepository.threadFixedUnixTime;
                    if (_appliedRevision != sample.Revision && fixedUnix <= 0)
                    {
                        time.ResetUnixTimeNowCached();
                        _appliedRevision = sample.Revision;
                        Log.LogInfo("[ServerClock] 游戏日历已同步: 偏移 " + sample.OffsetSeconds + " 秒，版本 " + sample.Revision);
                    }
                    long nativeUnix = time.UnixTimeNow();
                    long nativeServerUnix = (time.ServerTime().Ticks - 621355968000000000L) / 10000000L;
                    long nativeTransportUnix = (HTTPComm.ServerTime.serverTime.Ticks - 621355968000000000L) / 10000000L;
                    var status = new { pluginVersion = "3.5.1", checkedAt = DateTimeOffset.Now, revision = sample.Revision,
                        offsetSeconds = sample.OffsetSeconds, expectedUnix = now, nativeUnix, nativeServerUnix,
                        threadFixedUnix = fixedUnix, synced = fixedUnix <= 0 && Math.Abs(nativeUnix - now) <= 1 && Math.Abs(nativeServerUnix - now) <= 1,
                        nativeTransportUnix, transportClockSynced = Math.Abs(nativeTransportUnix - DateTimeOffset.UtcNow.ToUnixTimeSeconds()) <= 5,
                        saveBoundaryReady = _saveBoundaryReady, savePacketsCreated = Interlocked.Read(ref _savePacketsCreated),
                        lastSavePacket = Volatile.Read(ref _lastSavePacket),
                        lastFetchAgeSeconds = (double)(tick - sample.ReceivedTicks) / System.Diagnostics.Stopwatch.Frequency };
                    File.WriteAllText(Path.Combine(Paths.BepInExRootPath, "server-clock.json"),
                        JsonSerializer.Serialize(status, new JsonSerializerOptions { WriteIndented = true }), new UTF8Encoding(false));
                }
                catch (Exception e)
                {
                    string error = "native: " + e.GetType().Name + ": " + e.Message;
                    if (_error != error) Log.LogWarning("[ServerClock] 游戏时间核验暂时失败: " + e.GetType().Name);
                    _error = error;
                }
            }
        }

        private static class EventGate
        {
            private const int OvOpen = 1;
            private const int OvClosed = 2;
            private const int OvWindow = 3;

            private class OvInfo { public int Mode; public long Open; public long Close; public string Kind; public int Priority; }

            private static volatile Dictionary<string, OvInfo> _ovScope = new Dictionary<string, OvInfo>();
            internal static volatile HashSet<string> _forcedReleases = new HashSet<string>();
            private static volatile bool _evDirty;
            private static readonly HashSet<string> _evDirtyDone = new HashSet<string>();
            private static readonly Dictionary<Type, PropertyInfo> _piLabel = new Dictionary<Type, PropertyInfo>();

            public static void Install()
            {
                // 时间/状态闸门
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "IsOpened"), "EventOpenedPostfix", "SideEvent.IsOpened");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "IsInEventPeriod"), "EventOpenedPostfix", "SideEvent.IsInEventPeriod");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "IsInActivePeriod"), "EventOpenedPostfix", "SideEvent.IsInActivePeriod");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "GetEventPeriodCloseAt"), "SideClosePostfix", "SideEvent.GetEventPeriodCloseAt");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainScoreAttackEvent"), "IsOpened"), "EventOpenedPostfix", "ScoreAttack.IsOpened");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainScoreAttackEvent"), "GetCloseAt"), "SideClosePostfix", "ScoreAttack.GetCloseAt");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainEventPickUp"), "IsOpened"), "EventOpenedPostfix", "EventPickUp.IsOpened");
                // 菜单显示/解锁闸门
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "get_isDisplayed"), "EventOpenedPostfix", "SideEvent.isDisplayed");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEvent"), "get_canReleaseEvent"), "EventOpenedPostfix", "SideEvent.canReleaseEvent");
                // 仓储层注入（未 release 的活动不在结果里）
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEventRepository"), "FindAllActiveEvent"), "FindAllActivePostfix", "Repo.FindAllActiveEvent");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainEventPickUpRepository"), "FindAllVisibleList"), "FindAllVisiblePostfix", "Repo.FindAllVisibleList");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainScoreAttackEventRepository"), "FindAll"), "ScoreFindAllPostfix", "Repo.ScoreAttack.FindAll");
                // 头部选型（横幅/顶部当前活动）
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainSideEventRepository"), "get_topEvent"), "TopEventPostfix", "Repo.topEvent");
                // 遭遇战：入口走仓储当前活动选取
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainWaveBattleRepository"), "GetOrNullCurrentWaveBattle"), "RepoWaveCurrentPostfix", "Repo.WaveCurrent");
                // 恒星扫荡战线：isOpened 闸门 + 当前赛季入口
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainDimension"), "get_isOpened"), "EventOpenedPostfix", "Dimension.isOpened");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainDimensionRepository"), "get_current"), "DimensionCurrentPostfix", "Repo.DimensionCurrent");
                // 异时层EX：isOpened / isPlayable 闸门
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainStoryHardModeEx"), "get_isOpened"), "EventOpenedPostfix", "HardModeEx.isOpened");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainStoryHardModeEx"), "get_isPlayable"), "EventOpenedPostfix", "HardModeEx.isPlayable");
                // v2.2：战斗体自带 releaseLabel + 灰色入口 CanChallenge
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainRelease"), "IsOpened"), "ReleaseOpenedPostfix", "DomainRelease.IsOpened");
                // 修复核心：WaveBattleInitState.OnLoadComplete 的"期間終了"弹窗判定源
                // （waveBattle.release.IsClosed() 为 true 即跳 Expired 分支退回主界面）
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainRelease")
                    ?? MetadataCache.TypeByName("DomainRelease"), "IsClosed"),
                    "ReleaseClosedPostfix", "DomainRelease.IsClosed");
                // get_closeAt shares native code with unrelated field accessors.
                // Display times use each event/shop's dedicated methods; existing
                // exact-release field repairs below cover native inline reads.
                // 遭遇战入口静态闸门：isOpenWaveBattle（内部 GetOrNull(label).IsOpened）
                EvSafe(AccessTools.Property(MetadataCache.TypeByName("Lily.DomainWaveBattleRepository")
                    ?? MetadataCache.TypeByName("DomainWaveBattleRepository"), "isOpenWaveBattle")?.GetMethod,
                    "WaveIsOpenPostfix", "Wave.isOpen");
                // 排名期事件注入 + 相位强制 —— CheckIsPlayable 的"期间已结束"判定源
                // （rankingEvent 为 null 或三相位全 false 即弹窗退回）
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainWaveBattleRankingEventRepository")
                    ?? MetadataCache.TypeByName("DomainWaveBattleRankingEventRepository"), "GetOrNull", new[] { typeof(string) }),
                    "RankingEventGetOrNullPostfix", "Repo.RankingEvent.GetOrNull");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainWaveBattleRankingEvent")
                    ?? MetadataCache.TypeByName("DomainWaveBattleRankingEvent"), "get_isCollectionActive"),
                    "RankingPhasePostfix", "RankingEvent.isCollectionActive");
                // DomainRelease 实例获取即补丁 closeAt 字段——内联读取期间的判定源
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainReleaseRepository")
                    ?? MetadataCache.TypeByName("DomainReleaseRepository"), "GetOrNull"),
                    "ReleaseGetOrNullPostfix", "ReleaseRepo.GetOrNull");
                EvSafe(AccessTools.Method(MetadataCache.TypeByName("Lily.DomainScoreAttackEvent"), "get_CanChallenge"), "ScoreCanChallengePostfix", "ScoreAttack.CanChallenge");
            }

            public static void ClearScope()
            {
                _ovScope = new Dictionary<string, OvInfo>();
                _forcedReleases = new HashSet<string>();
                _evDirtyDone.Clear();
            }

            private static void EvSafe(MethodInfo target, string postfixName, string tag)
            {
                if (target == null) { Log.LogWarning("[EventGate] 未找到目标方法: " + tag); return; }
                try
                {
                    var mi = typeof(EventGate).GetMethod(postfixName,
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
            public static void FetchEventScope()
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
                            if (e.TryGetProperty("kind", out var legacyKind) && legacyKind.GetString() == "exchange")
                                continue;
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
                                        info.Open = EvParseJstUnix(oa.GetString());
                                    if (ovEl.TryGetProperty("closeAt", out var ca) && ca.ValueKind == JsonValueKind.String)
                                        info.Close = EvParseJstUnix(ca.GetString());
                                    if (info.Open == 0 && info.Close == 0)
                                        info.Mode = OvOpen; // 无边界的窗口覆盖退化为强开
                                    break;
                                default:
                                    continue; // auto / 未知模式：不下发
                            }
                            next[label] = info;
                        }
                    }
                    // v1.5：全字段签名比对，任一字段变化都刷新
                    if (EvSig(_ovScope) == EvSig(next)) return;
                    _ovScope = next;
                    _evDirty = true; // 通知仓储层清缓存重建
                    // v2.2：score/wave/dimension 覆盖派生强制开放的 release 标签
                    // （战斗体/入口自带 releaseLabel，活动事件的强开覆盖不到它们）
                    var rel = new HashSet<string>();
                    foreach (var kv in next)
                    {
                        if (kv.Value.Kind == "hardmodeex")
                        {
                            // StoryHardModeEx_MC03_21 → release.StoryHardModeEx_MC03_21（直加前缀）
                            rel.Add("release." + kv.Key);
                            continue;
                        }
                        if (kv.Value.Kind != "score" && kv.Value.Kind != "wave" && kv.Value.Kind != "dimension") continue;
                        var m = Regex.Match(kv.Key, "(\\d+)$");
                        if (!m.Success) continue;
                        var num = int.Parse(m.Groups[1].Value);
                        if (kv.Value.Kind == "score") rel.Add("release.scoreattack_" + num);
                        else if (kv.Value.Kind == "wave")
                        {
                            // wave 家族：主期 + 排名期 + 结果期（进图后的期间判定用子标签）
                            var w = num.ToString("D2");
                            rel.Add("release.waveBattle_" + w);
                            rel.Add("release.waveBattle_" + w + "_ranking");
                            rel.Add("release.waveBattle_" + w + "_result");
                        }
                        else rel.Add("release.dimension_" + num.ToString("D2"));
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
            private static string EvSig(Dictionary<string, OvInfo> d)
            {
                return string.Join(";", d.OrderBy(k => k.Key)
                    .Select(kv => kv.Key + ":" + kv.Value.Mode + ":" + kv.Value.Open + ":" + kv.Value.Close + ":" + kv.Value.Priority));
            }

            // JST 墙钟 → unix（override 窗口按面板口径为 JST）
            private static long EvParseJstUnix(string s)
            {
                if (string.IsNullOrWhiteSpace(s)) return 0;
                if (!DateTime.TryParseExact(s.Trim(), JsonTimeFormat,
                    CultureInfo.InvariantCulture, DateTimeStyles.None, out var t)) return 0;
                return new DateTimeOffset(t, TimeSpan.FromHours(9)).ToUnixTimeSeconds();
            }

            private static long EvNowUnix() => NowUnix();

            // ---- 覆盖判定 ----
            private static OvInfo EvOvOf(string label)
            {
                if (label == null || _ovScope.Count == 0) return null;
                return _ovScope.TryGetValue(label, out var ov) ? ov : null;
            }

            private static PropertyInfo EvLabelPi(Type t)
            {
                lock (_piLabel)
                {
                    if (_piLabel.TryGetValue(t, out var pi)) return pi;
                    pi = t.GetProperty("label", BF) ?? t.GetProperty("label");
                    _piLabel[t] = pi;
                    return pi;
                }
            }

            private static string EvLabelOf(object instance)
            {
                try
                {
                    if (instance == null) return null;
                    var pi = EvLabelPi(instance.GetType());
                    return pi?.GetValue(instance) as string;
                }
                catch { return null; }
            }

            private static bool EvWithin(OvInfo ov)
            {
                var now = EvNowUnix();
                if (ov.Open > 0 && now < ov.Open) return false;
                if (ov.Close > 0 && now > ov.Close) return false;
                return true;
            }

            internal static void EvNote(string tag, string msg)
            {
                var key = tag + "|" + msg;
                if (_logged.Add(key))
                    Log.LogInfo("[EventGate] " + tag + " → " + msg);
            }

            // IsOpened / IsInEventPeriod / IsInActivePeriod / isDisplayed /
            // canReleaseEvent 通用 postfix：强开=true、强关=false、窗口=窗口内判定
            // 诊断：无覆盖匹配且判定为 false 的 gate（含遭遇战 SideEvent 的真实标签）
            internal static bool HasActiveWaveOverride()
            {
                foreach (var kv in _ovScope)
                {
                    if (kv.Value.Kind == "wave" && kv.Value.Mode != OvClosed
                        && (kv.Value.Mode == OvOpen || EvWithin(kv.Value))) return true;
                }
                return false;
            }

            private static void EventOpenedPostfix(object __instance, ref bool __result)
            {
                if (__instance == null) return;
                var lbl = EvLabelOf(__instance);
                var ov = EvOvOf(lbl);
                if (ov == null)
                {
                    // 诊断：无覆盖匹配且判定为 false 的 gate（含遭遇战 SideEvent 的真实标签）
                    if (!__result && lbl != null) EvNote("gate-off", lbl + " → False");
                    // 兜底：遭遇战 SideEvent 为客户端合成域对象，标签可能与覆盖标签
                    // （WaveBattle0007）存在大小写/前缀差异——含 wavebattle 即随 wave 覆盖放行
                    if (!__result && lbl != null && lbl.IndexOf("wavebattle", StringComparison.OrdinalIgnoreCase) >= 0
                        && HasActiveWaveOverride())
                    {
                        __result = true;
                        EvNote("gate", lbl + " → True (wave-family)");
                    }
                    return;
                }
                bool target;
                switch (ov.Mode)
                {
                    case OvOpen: target = true; break;
                    case OvClosed: target = false; break;
                    default: target = EvWithin(ov); break;
                }
                if (__result != target)
                {
                    __result = target;
                    EvNote("gate", EvLabelOf(__instance) + " → " + target);
                }
            }

            // GetEventPeriodCloseAt / GetCloseAt / GetClosedAt postfix：
            // 窗口/强开时抬高闭窗；长期（无界）置 0 与原生无闭窗一致
            private static void SideClosePostfix(object __instance, ref long __result)
            {
                try
                {
                    if (__instance == null) return;
                    var ov = EvOvOf(EvLabelOf(__instance));
                    if (ov == null) return;
                    if (ov.Mode == OvClosed) return; // 关闭态不需要展示窗口
                    if (ov.Mode == OvWindow && ov.Close == 0)
                    {
                        // 长期（无界）：与原生无闭窗活动一致，展示值直接置 0
                        if (__result != 0) { __result = 0; EvNote("close-none", EvLabelOf(__instance)); }
                        return;
                    }
                    long close = ov.Mode == OvWindow
                        ? ov.Close
                        : EvNowUnix() + 30L * 86400; // 强开（无界）给 30 天展示窗
                    if (__result < close)
                    {
                        __result = close;
                        EvNote("close", EvLabelOf(__instance) + " → " + close);
                    }
                }
                catch { }
            }

            // 仓储层注入共用体：强关的剔除；强开/窗口内的若不在结果里
            // （未 release 的活动不会自然出现），经 Get(label) 取域对象后 Add。
            // 窗口外的注入目标跳过，保持窗口语义。三个仓储共用本逻辑。
            private static void RepoFix(object __instance, object __result, string kind)
            {
                try
                {
                    if (__instance == null || __result == null) return;
                    // 作用域变脏后清本仓储 domainCache，强制重建活动对象
                    if (_evDirty)
                    {
                        var tn = __instance.GetType().FullName;
                        if (_evDirtyDone.Add(tn))
                        {
                            var dc = __instance.GetType().GetProperty("domainCache", BF);
                            var d = dc?.GetValue(__instance);
                            d?.GetType().GetMethod("Clear")?.Invoke(d, null);
                            EvNote("cache-clear", tn);
                        }
                    }
                    if (_ovScope.Count == 0) return;
                    var listType = __result.GetType();
                    var addM = listType.GetMethod("Add");
                    var removeM = listType.GetMethod("Remove");
                    if (addM == null || removeM == null) return;
                    var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                    if (getM == null) return;

                    // Il2Cpp 泛型 List 不能转 System IEnumerable，走反射枚举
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
                        var lbl = EvLabelOf(it);
                        if (lbl == null) continue;
                        var ov = EvOvOf(lbl);
                        if (ov != null && ov.Mode == OvClosed)
                        {
                            removeM.Invoke(__result, new[] { it });
                            EvNote("repo-remove", lbl);
                            continue;
                        }
                        present.Add(lbl);
                    }

                    // 再注入强开/窗口内
                    foreach (var kv in _ovScope.ToList())
                    {
                        if (kv.Value.Kind != kind) continue;
                        if (kv.Value.Mode == OvClosed) continue;
                        if (present.Contains(kv.Key)) continue;
                        if (kv.Value.Mode == OvWindow && !EvWithin(kv.Value)) continue;
                        object inst = null;
                        try { inst = getM.Invoke(__instance, new object[] { kv.Key }); }
                        catch { inst = null; }
                        if (inst == null) { EvNote("repo-miss", kv.Key); continue; }
                        addM.Invoke(__result, new[] { inst });
                        EvNote("repo-add", kv.Key);
                    }
                }
                catch (Exception e)
                {
                    EvNote("repo-err", e.GetType().Name + ": " + e.Message);
                }
            }

            // SideEvent 仓储：FindAllActiveEvent
            private static void FindAllActivePostfix(object __instance, object __result)
                => RepoFix(__instance, __result, "side");

            // PickUp 仓储：FindAllVisibleList
            private static void FindAllVisiblePostfix(object __instance, object __result)
                => RepoFix(__instance, __result, "pickup");

            // ScoreAttack 仓储：FindAll
            private static void ScoreFindAllPostfix(object __instance, object __result)
                => RepoFix(__instance, __result, "score");

            // v1.4 头部选型：有生效覆盖（强开/窗口内）的活动按 priority 赢得
            // topEvent —— 顶部横幅/当前活动跟随面板排期。
            private static void TopEventPostfix(object __instance, ref object __result)
            {
                try
                {
                    if (__instance == null || _ovScope.Count == 0) return;
                    string best = null;
                    int bestP = int.MinValue;
                    foreach (var kv in _ovScope.ToList())
                    {
                        if (kv.Value.Kind != "side") continue;
                        if (kv.Value.Mode == OvClosed) continue;
                        if (kv.Value.Mode == OvWindow && !EvWithin(kv.Value)) continue;
                        if (kv.Value.Priority > bestP) { bestP = kv.Value.Priority; best = kv.Key; }
                    }
                    if (best == null || best == EvLabelOf(__result)) return;
                    var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                    if (getM == null) return;
                    object inst = null;
                    try { inst = getM.Invoke(__instance, new object[] { best }); }
                    catch { inst = null; }
                    if (inst == null) { EvNote("top-miss", best); return; }
                    __result = inst;
                    EvNote("top", best);
                }
                catch (Exception e)
                {
                    EvNote("top-err", e.GetType().Name + ": " + e.Message);
                }
            }

            // 遭遇战：入口走 GetOrNullCurrentWaveBattle。强开/窗口内且非当前
            // 结果 → Get(label) 注入；强关 → 置 null。
            private static void RepoWaveCurrentPostfix(object __instance, ref object __result)
            {
                try
                {
                    Note("wave-cur", "called, native=" + (EvLabelOf(__result) ?? "<null>"));
                    if (__instance == null || _ovScope.Count == 0)
                    {
                        EvPatchWaveTerm(__result);
                        return;
                    }
                    string best = null;
                    foreach (var kv in _ovScope.ToList())
                    {
                        if (kv.Value.Kind != "wave") continue;
                        if (kv.Value.Mode == OvClosed) continue;
                        if (kv.Value.Mode == OvWindow && !EvWithin(kv.Value)) continue;
                        best = kv.Key; // 单一当前遭遇战：取第一个生效覆盖
                        break;
                    }
                    var curLabel = EvLabelOf(__result);
                    if (curLabel != null)
                    {
                        var curOv = EvOvOf(curLabel);
                        if (curOv != null && curOv.Mode == OvClosed)
                        {
                            __result = null;
                            EvNote("wave-remove", curLabel);
                            return;
                        }
                    }
                    if (best == null || best == curLabel)
                    {
                        EvPatchWaveTerm(__result);
                        return;
                    }
                    var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                    if (getM == null) return;
                    object inst = null;
                    try { inst = getM.Invoke(__instance, new object[] { best }); }
                    catch { inst = null; }
                    if (inst == null) { EvNote("wave-miss", best); return; }
                    __result = inst;
                    EvNote("wave-set", best);
                    EvPatchWaveTerm(inst);
                }
                catch (Exception e)
                {
                    EvNote("wave-err", e.GetType().Name + ": " + e.Message);
                }
            }

            // 缓存域对象的期间字段补丁：横幅"即将结束"与点击判定都直读
            // DomainRelease.closeAtUnixTimeSeconds 字段（IL2CPP 内联，绕过属性钩子）。
            // 在 GetOrNullCurrentWaveBattle 返回时改写，后续任何读取都看到未来时间。
            private static void EvPatchWaveTerm(object waveBattle)
            {
                try
                {
                    if (waveBattle == null) return;
                    var lbl = EvLabelOf(waveBattle);
                    if (lbl == null) return;
                    var ov = EvOvOf(lbl);
                    if (ov == null || ov.Mode == OvClosed) return;
                    if (ov.Mode == OvWindow && !EvWithin(ov)) return;
                    var t = waveBattle.GetType();
                    EvPatchRelease(t.GetProperty("release", BF)?.GetValue(waveBattle));
                    var re = t.GetProperty("rankingEvent", BF)?.GetValue(waveBattle);
                    if (re != null)
                    {
                        var rt = re.GetType();
                        EvPatchRelease(rt.GetProperty("releaseRanking", BF)?.GetValue(re));
                        EvPatchRelease(rt.GetProperty("releaseResult", BF)?.GetValue(re));
                    }
                    EvNote("wave-patch", lbl);
                }
                catch (Exception e)
                {
                    EvNote("wave-patch-err", e.GetType().Name + ": " + e.Message);
                }
            }

            private static void EvPatchRelease(object rel)
            {
                try
                {
                    if (rel == null) return;
                    var f = rel.GetType().GetField("closeAtUnixTimeSeconds", BF);
                    f?.SetValue(rel, EvNowUnix() + 30L * 86400);
                }
                catch { }
            }

            // 恒星扫荡战线：当前赛季入口 get_current（与遭遇战同构）。
            private static void DimensionCurrentPostfix(object __instance, ref object __result)
            {
                try
                {
                    if (__instance == null || _ovScope.Count == 0) return;
                    string best = null;
                    foreach (var kv in _ovScope.ToList())
                    {
                        if (kv.Value.Kind != "dimension") continue;
                        if (kv.Value.Mode == OvClosed) continue;
                        if (kv.Value.Mode == OvWindow && !EvWithin(kv.Value)) continue;
                        best = kv.Key; // 单一当前赛季：取第一个生效覆盖
                        break;
                    }
                    var curLabel = EvLabelOf(__result);
                    if (curLabel != null)
                    {
                        var curOv = EvOvOf(curLabel);
                        if (curOv != null && curOv.Mode == OvClosed)
                        {
                            __result = null;
                            EvNote("dim-remove", curLabel);
                            return;
                        }
                    }
                    if (best == null || best == curLabel) return;
                    var getM = __instance.GetType().GetMethod("GetOrNull", new[] { typeof(string) });
                    if (getM == null) return;
                    object inst = null;
                    try { inst = getM.Invoke(__instance, new object[] { best }); }
                    catch { inst = null; }
                    if (inst == null) { EvNote("dim-miss", best); return; }
                    __result = inst;
                    EvNote("dim-set", best);
                }
                catch (Exception e)
                {
                    EvNote("dim-err", e.GetType().Name + ": " + e.Message);
                }
            }

            // v2.2：release 求值放行 —— 战斗体（MasterScoreAttackBattle 等）自带
            // releaseLabel，活动事件的强开覆盖不到它们；score 覆盖派生的标签在此放行。
            private static void ReleaseOpenedPostfix(object __instance, ref bool __result)
            {
                if (ExchangeGate.TryReleaseOpen(EvLabelOf(__instance), out var exchangeOpen))
                {
                    __result = exchangeOpen;
                    return;
                }
                if (__result) return;
                var lbl = EvLabelOf(__instance);
                if (lbl == null) return;
                if (_forcedReleases.Contains(lbl))
                {
                    __result = true;
                    // 抬高 closeAt 字段本体：IL2CPP 会内联读取该字段，
                    // 绕过 get_closeAt/get_releaseStatus 钩子的"期间已结束"判定
                    try
                    {
                        var f = __instance.GetType().GetField("closeAtUnixTimeSeconds", BF);
                        f?.SetValue(__instance, EvNowUnix() + 30L * 86400);
                    }
                    catch { }
                    EvNote("release", lbl);
                }
            }

            // 修复核心：WaveBattleInitState.OnLoadComplete 的"期間終了"弹窗判定源——
            // release.IsClosed() 为 true 即转 Expired 分支退回主界面。
            // 与 IsOpened 对称：强制放行标签一律视为未结束。
            private static void ReleaseClosedPostfix(object __instance, ref bool __result)
            {
                if (ExchangeGate.TryReleaseClosed(EvLabelOf(__instance), out var exchangeClosed))
                {
                    __result = exchangeClosed;
                    return;
                }
                if (!__result || __instance == null) return;
                var lbl = EvLabelOf(__instance);
                if (lbl == null) return;
                if (_forcedReleases.Contains(lbl))
                {
                    __result = false;
                    EvNote("release-isclosed", lbl + " → False");
                }
            }

            // 遭遇战入口静态闸门：有生效 wave 覆盖时强制开放
            private static void WaveIsOpenPostfix(ref bool __result)
            {
                if (__result) return;
                if (!HasActiveWaveOverride()) return;
                __result = true;
                EvNote("wave-isopen", "isOpenWaveBattle → True");
            }

            // 标签 → wave 覆盖编号：WaveBattleRanking_07 / WaveBattle0007 等均映射到
            // _ovScope 的 "WaveBattle0007"（MasterWaveBattle.label 为 4 位编号）
            private static bool TryWaveRankingNum(string label, out int num)
            {
                num = 0;
                if (label == null || _ovScope.Count == 0) return false;
                var m = Regex.Match(label, "(\\d+)\\s*$");
                if (!m.Success) return false;
                num = int.Parse(m.Groups[1].Value);
                return _ovScope.ContainsKey("WaveBattle" + num.ToString("D4"));
            }

            // 排名期事件注入：原生 GetOrNull 因排名期/结果期已结束而不返回该域对象，
            // CheckIsPlayable 的 rankingEvent == null 分支即"期间已结束"弹窗
            private static void RankingEventGetOrNullPostfix(object __instance, string waveBattleLabel, ref object __result)
            {
                try
                {
                    if (__result != null || __instance == null || waveBattleLabel == null) return;
                    int num;
                    if (!TryWaveRankingNum(waveBattleLabel, out num) || !HasActiveWaveOverride()) return;
                    var getM = __instance.GetType().GetMethod("Get", new[] { typeof(string) });
                    if (getM == null) return;
                    object inst = null;
                    try { inst = getM.Invoke(__instance, new object[] { waveBattleLabel }); }
                    catch { inst = null; }
                    if (inst == null) { EvNote("rank-miss", waveBattleLabel); return; }
                    __result = inst;
                    EvNote("rank-set", waveBattleLabel);
                }
                catch (Exception e)
                {
                    EvNote("rank-err", e.GetType().Name + ": " + e.Message);
                }
            }

            // DomainRelease 实例获取即补丁 closeAt 字段：内联读取期间的判定源。
            // 强制放行标签的实例 closeAt 已过 → 任何直读字段的期间检查都能通过。
            private static void ReleaseGetOrNullPostfix(ref object __result)
            {
                try
                {
                    if (__result == null) return;
                    var lbl = EvLabelOf(__result);
                    if (lbl == null || !_forcedReleases.Contains(lbl)) return;
                    var f = __result.GetType().GetField("closeAtUnixTimeSeconds", BF);
                    if (f == null) return;
                    f.SetValue(__result, EvNowUnix() + 30L * 86400);
                    EvNote("release-field", lbl + " closeAt → +30d");
                }
                catch { }
            }

            // 相位强制：排名期/结果期 release 均已过期，三相位全 false → "期间已结束"。
            // 有生效 wave 覆盖时强制 isCollectionActive = true（可挑战状态）。
            // 注意：排名事件域对象的 label 属性可能为 null，故不按标签过滤。
            private static void RankingPhasePostfix(object __instance, ref bool __result)
            {
                try
                {
                    if (__result || __instance == null) return;
                    if (!HasActiveWaveOverride()) return;
                    var lbl = EvLabelOf(__instance);
                    __result = true;
                    EvNote("rank-phase", (lbl ?? "<null>") + " isCollectionActive → True");
                }
                catch { }
            }

            // 灰色入口：CanChallenge 走原生挑战条件链（章节进度等），与时间闸门
            // 无关 —— 有生效 score 覆盖时强制放行。
            private static void ScoreCanChallengePostfix(object __instance, ref bool __result)
            {
                if (__result || __instance == null) return;
                var ov = EvOvOf(EvLabelOf(__instance));
                if (ov == null || ov.Kind != "score") return;
                if (ov.Mode == OvClosed) return;
                if (ov.Mode == OvWindow && !EvWithin(ov)) return;
                __result = true;
                EvNote("can-challenge", EvLabelOf(__instance));
            }

        }

    }
}
