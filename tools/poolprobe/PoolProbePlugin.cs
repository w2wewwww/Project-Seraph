using System;
using System.Collections.Generic;
using System.Reflection;
using System.Runtime.InteropServices;
using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using HarmonyLib;

namespace Seraph.PoolProbe
{
    // 只读诊断插件：卡池页面打开时对比「服务器下发列表」与「客户端实际渲染列表」，
    // 并对差异池打印客户端本地窗口判定（IsOpened / GetOpenAt / GetCloseAt / master.ReleaseLabel），
    // 用于定位 65001601 已下发却不显示的闸门。全部走反射 + dynamic 之外的安全调用，不 patch 高频 getter。
    [BepInPlugin("seraph.poolprobe", "PoolProbe", "1.0.0")]
    public class PoolProbePlugin : BasePlugin
    {
        internal static new ManualLogSource Log;
        private static long _t0;
        private static long Elapsed => (DateTime.UtcNow.Ticks - _t0) / TimeSpan.TicksPerMillisecond;
        private static DateTime _lastProbe = DateTime.MinValue;

        public override void Load()
        {
            Log = base.Log;
            _t0 = DateTime.UtcNow.Ticks;
            Log.LogInfo("[PoolProbe] plugin loaded");

            // 官服保护：仅当 clientpatch.toml 为私服 profile（api_base 指向本地）才挂钩
            if (!PrivateMode())
            {
                Log.LogWarning("[PoolProbe] 未检测到私服 clientpatch 标志 → 官服模式，不挂钩任何方法");
                return;
            }

            var hm = new Harmony("seraph.poolprobe");
            var baseState = AccessTools.TypeByName("Lily.LilyCommonStateBehaviour");
            if (baseState == null) { Log.LogWarning("[PoolProbe] LilyCommonStateBehaviour not found"); return; }
            var m = AccessTools.Method(baseState, "OnStateBegin");
            if (m == null) { Log.LogWarning("[PoolProbe] OnStateBegin not found"); return; }
            hm.Patch(m, postfix: new HarmonyMethod(typeof(PoolProbePlugin).GetMethod(nameof(StatePostfix), BindingFlags.NonPublic | BindingFlags.Static)));
            Log.LogInfo("[PoolProbe] hooked LilyCommonStateBehaviour.OnStateBegin");
        }

        private static bool PrivateMode()
        {
            try
            {
                var f = System.IO.Path.Combine(BepInEx.Paths.GameRootPath, "clientpatch", "clientpatch.toml");
                if (!System.IO.File.Exists(f)) return false;
                var txt = System.IO.File.ReadAllText(f);
                return System.Text.RegularExpressions.Regex.IsMatch(txt, "api_base\\s*=\\s*\"[^\"]*127\\.0\\.0\\.1");
            }
            catch { return false; }
        }

        [DllImport("GameAssembly.dll")]
        private static extern IntPtr il2cpp_object_get_class(IntPtr obj);
        [DllImport("GameAssembly.dll")]
        private static extern IntPtr il2cpp_class_get_name(IntPtr klass);

        private static string RealTypeName(object instance)
        {
            var b = instance as Il2CppInterop.Runtime.InteropTypes.Il2CppObjectBase;
            if (b != null)
            {
                try
                {
                    var klass = il2cpp_object_get_class(b.Pointer);
                    return Marshal.PtrToStringAnsi(il2cpp_class_get_name(klass));
                }
                catch { }
            }
            return instance?.GetType().Name ?? "null";
        }

        private static void StatePostfix(object __instance)
        {
            try
            {
                var name = RealTypeName(__instance);
                if (name == "LotteryTopState" && (DateTime.Now - _lastProbe).TotalSeconds > 2)
                {
                    _lastProbe = DateTime.Now;
                    Probe("gacha-opened");
                }
            }
            catch (Exception e)
            {
                Log.LogWarning($"[PoolProbe] postfix error: {e.GetType().Name}: {e.Message}");
            }
        }

        // ---- reflection helpers over il2cpp interop wrappers ----
        private static object Prop(object o, string name)
        {
            if (o == null) return null;
            var p = o.GetType().GetProperty(name, BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic);
            return p?.GetValue(o);
        }

        private static object Call(object o, string name, params object[] args)
        {
            if (o == null) throw new NullReferenceException("call on null: " + name);
            foreach (var m in o.GetType().GetMethods(BindingFlags.Public | BindingFlags.Instance | BindingFlags.NonPublic))
            {
                if (m.Name != name || m.IsStatic) continue;
                var ps = m.GetParameters();
                if (ps.Length != args.Length) continue;
                bool ok = true;
                for (int i = 0; i < ps.Length; i++)
                {
                    if (args[i] == null)
                    {
                        var pt = ps[i].ParameterType;
                        if (pt.IsValueType && Nullable.GetUnderlyingType(pt) == null) ok = false;
                    }
                    else if (ps[i].ParameterType.IsPrimitive && args[i].GetType() != ps[i].ParameterType)
                    {
                        try { args[i] = Convert.ChangeType(args[i], ps[i].ParameterType); } catch { ok = false; }
                    }
                }
                if (!ok) continue;
                try { return m.Invoke(o, args); }
                catch (TargetInvocationException tie) { throw tie.InnerException ?? tie; }
            }
            throw new MissingMethodException(o.GetType().Name + "." + name + "/" + args.Length);
        }

        private static object StaticCall(string typeName, string method, params object[] args)
        {
            var t = AccessTools.TypeByName(typeName);
            if (t == null) throw new TypeLoadException(typeName);
            foreach (var m in t.GetMethods(BindingFlags.Public | BindingFlags.Static | BindingFlags.NonPublic))
            {
                if (m.Name != method || m.GetParameters().Length != args.Length) continue;
                try { return m.Invoke(null, args); }
                catch (TargetInvocationException tie) { throw tie.InnerException ?? tie; }
            }
            throw new MissingMethodException(typeName + "." + method);
        }

        private static int Count(object list) => (int)Prop(list, "Count");
        private static object Item(object list, int i) => Call(list, "get_Item", i);
        private static bool Contains(object list, long id)
        {
            try { return (bool)Call(list, "Contains", id); } catch { return false; }
        }

        private static string Ts(object v)
        {
            try
            {
                long x = Convert.ToInt64(v);
                if (x <= 0) return "(" + x + ")";
                var u = DateTime.UnixEpoch.AddSeconds(x);
                return $"{x} => {u:yyyy-MM-dd HH:mm:ss} UTC / {u.AddHours(9):yyyy-MM-dd HH:mm:ss} JST";
            }
            catch { return v?.ToString() ?? "null"; }
        }

        private static void Probe(string trigger)
        {
            try
            {
                Log.LogInfo($"[PoolProbe] === probe ({trigger}) t={Elapsed}ms ===");
                var domainT = AccessTools.TypeByName("Lily.Domain");
                var activeRepo = domainT.GetProperty("activeLotteryShop", BindingFlags.Public | BindingFlags.Static).GetValue(null);
                var shopRepo = domainT.GetProperty("lotteryShop", BindingFlags.Public | BindingFlags.Static).GetValue(null);

                var delivered = Call(activeRepo, "FindAll");
                int dCount = Count(delivered);
                Log.LogInfo($"[PoolProbe] delivered(FindAll) count={dCount} has1601={Contains(delivered, 65001601)} IsActive1601={(bool)Call(activeRepo, "IsActive", 65001601L)} IsNeedRefresh={(bool)Call(activeRepo, "IsNeedRefresh")} nextRefresh={Prop(activeRepo, "nextRefreshTime")}");

                var active = Call(shopRepo, "GetActiveShopList");
                int aCount = Count(active);
                var activeIds = new HashSet<long>();
                for (int i = 0; i < aCount; i++)
                    try { activeIds.Add((long)Prop(Item(active, i), "id")); } catch { }
                Log.LogInfo($"[PoolProbe] GetActiveShopList count={aCount}");

                var missing = new List<string>();
                for (int i = 0; i < dCount; i++)
                {
                    long id;
                    try { id = (long)Item(delivered, i); } catch { continue; }
                    if (!activeIds.Contains(id))
                        missing.Add(Describe(shopRepo, id, true));
                }
                Log.LogInfo($"[PoolProbe] delivered-but-not-shown: {missing.Count}");
                int shown = 0;
                foreach (var line in missing)
                {
                    if (shown++ >= 40) { Log.LogInfo($"[PoolProbe] … {missing.Count - 40} more"); break; }
                    Log.LogInfo("[PoolProbe] MISSING " + line);
                }

                // controls: always probe these
                foreach (long id in new long[] { 65001601, 65001604, 65001611, 65001614 })
                    Log.LogInfo($"[PoolProbe] PROBE-{id} " + Describe(shopRepo, id, false));
            }
            catch (Exception e)
            {
                Log.LogError($"[PoolProbe] probe failed: {e.GetType().Name}: {e.Message}\n{e.StackTrace}");
            }
        }

        private static string Describe(object shopRepo, long id, bool fromMissing)
        {
            var sb = new System.Text.StringBuilder();
            sb.Append($"id={id}");
            try
            {
                object shop = Call(shopRepo, "GetOrNull", id);
                if (shop == null) return sb.Append(" domain=null").ToString();
                sb.Append($" label={Prop(shop, "label")}");
                object master = Prop(shop, "master");
                string releaseLabel = master != null ? (string)Prop(master, "ReleaseLabel") : null;
                sb.Append($" release={releaseLabel}");
                sb.Append($" IsOpened={(bool)Call(shop, "IsOpened")}");
                sb.Append($" IsExpired={(bool)Call(shop, "IsExpired")}");
                sb.Append($" openAt={Ts(Call(shop, "GetOpenAt"))}");
                sb.Append($" closeAt={Ts(Call(shop, "GetCloseAt"))}");
                sb.Append($" displayed={(bool)Prop(shop, "isDisplayed")}");
                sb.Append($" tabType={Prop(shop, "tabType")}");
                sb.Append($" notItemHide={(bool)Prop(shop, "notHasItemThenHide")}");
                sb.Append($" termEnd={(bool)Prop(shop, "disableDisplayTermEnd")}");
                try { sb.Append($" forceHide={(bool)Prop(shop, "IsForceHide")}"); } catch { }
                sb.Append($" userRow={(Prop(shop, "user") != null)}");
                if (releaseLabel != null)
                    try { sb.Append($" luaIsOpened={(bool)StaticCall("LuaMethod", "IsOpened", releaseLabel)}"); } catch (Exception e) { sb.Append($" luaIsOpened=ERR:{e.GetType().Name}"); }
            }
            catch (Exception e)
            {
                sb.Append($" ERR({e.GetType().Name}: {e.Message})");
            }
            return sb.ToString();
        }
    }
}
