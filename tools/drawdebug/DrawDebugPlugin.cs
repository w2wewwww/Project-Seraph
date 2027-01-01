using System;
using System.Collections.Generic;
using System.Reflection;
using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using HarmonyLib;

namespace Seraph.DrawDebug
{
    // 诊断插件 v2 —— 最小挂钩集：
    //  1. LilyCommonStateBehaviour.OnStateBegin/End（基类声明方法只 patch 一次，
    //     prefix 里用 __instance.GetType() 区分具体状态）
    //  2. LotteryConnectState.<OnLoadComplete>b__17_6（10 连成功回调）
    // 高频属性 getter 与编译器闭包不再挂钩（v1 的 23 补丁集会引发启动崩溃）。
    [BepInPlugin("seraph.drawdebug", "DrawDebug", "2.0.0")]
    public class DrawDebugPlugin : BasePlugin
    {
        internal static new ManualLogSource Log;

        private static long _t0;
        private static long Elapsed => (DateTime.UtcNow.Ticks - _t0) / TimeSpan.TicksPerMillisecond;

        public override void Load()
        {
            Log = base.Log;
            _t0 = DateTime.UtcNow.Ticks;
            Log.LogInfo("[DrawDebug] plugin v2 loaded");

            // 捕获游戏自身的 Unity 日志（错误/异常/警告）——冻结瞬间的客户端报错会在这里现形
            UnityEngine.Application.add_logMessageReceived(new System.Action<string, string, UnityEngine.LogType>((condition, stackTrace, type) =>
            {
                try
                {
                    if (type != UnityEngine.LogType.Log)
                        Log.LogInfo($"[UnityLog][{Elapsed}ms][{type}] {condition}");
                }
                catch { }
            }));

            var hm = new Harmony("seraph.drawdebug");

            // 1) 状态机基类：所有抽卡相关状态的进入/退出
            var baseState = AccessTools.TypeByName("Lily.LilyCommonStateBehaviour");
            if (baseState != null)
            {
                Safe(hm, AccessTools.Method(baseState, "OnStateBegin"), nameof(StateBeginPrefix), null, null, "LilyCommonStateBehaviour.OnStateBegin");
                Safe(hm, AccessTools.Method(baseState, "OnStateEnd"), nameof(StateEndPrefix), null, null, "LilyCommonStateBehaviour.OnStateEnd");
            }
            else Log.LogWarning("[DrawDebug] LilyCommonStateBehaviour 未找到");

            // 2) 10 连成功回调 + OnLoadComplete + HcSync
            var lcs = AccessTools.TypeByName("Lily.LotteryConnectState");
            if (lcs != null)
            {
                Safe(hm, AccessTools.Method(lcs, "OnLoadComplete"), nameof(DrawCallbackPrefix), null, nameof(DrawCallbackFinalizer), "LotteryConnectState.OnLoadComplete");
                Safe(hm, AccessTools.Method(lcs, "HcSync"), nameof(DrawCallbackPrefix), null, nameof(DrawCallbackFinalizer), "LotteryConnectState.HcSync");
                Safe(hm, AccessTools.Method(lcs, "CreateEntity"), nameof(DrawCallbackPrefix), null, null, "LotteryConnectState.CreateEntity");
                foreach (var m in AccessTools.GetDeclaredMethods(lcs))
                {
                    if (m.Name.StartsWith("<OnLoadComplete>") && m.Name.EndsWith("_6"))
                        Safe(hm, m, nameof(DrawCallbackPrefix), null, nameof(DrawCallbackFinalizer), m.Name);
                }
            }
            else Log.LogWarning("[DrawDebug] LotteryConnectState 未找到");

            // 3) DCC 增量通信：delta 应用后的 push/confirm 流程
            var dcc = AccessTools.TypeByName("DeltaCommController");
            if (dcc != null)
            {
                foreach (var mName in new[] { "Sync", "SyncWithSplit", "Confirm", "InConfirmAndPullPhase", "ClearPackets", "Suspend", "Resume" })
                    Safe(hm, AccessTools.Method(dcc, mName), nameof(DccPrefix), null, null, "DeltaCommController." + mName);
                // 队列计数：值变化才打印，观察 delta 是否入队
                Safe(hm, AccessTools.Method(dcc, "QueueCount"), null, nameof(QueueCountPostfix), null, "DeltaCommController.QueueCount");
            }
            else Log.LogWarning("[DrawDebug] DeltaCommController 未找到");

            Log.LogInfo("[DrawDebug] v2 挂钩完成");
        }

        private void Safe(Harmony hm, MethodInfo target, string prefixName, string postfixName, string finalizerName, string tag)
        {
            if (target == null) { Log.LogWarning($"[DrawDebug] 未找到: {tag}"); return; }
            try
            {
                var self = GetType();
                hm.Patch(target,
                    prefix: prefixName != null ? new HarmonyMethod(selfGetMethod(self, prefixName)) : null,
                    postfix: postfixName != null ? new HarmonyMethod(selfGetMethod(self, postfixName)) : null,
                    finalizer: finalizerName != null ? new HarmonyMethod(selfGetMethod(self, finalizerName)) : null);
                Log.LogInfo($"[DrawDebug] 已挂钩: {tag}");
            }
            catch (Exception e)
            {
                Log.LogWarning($"[DrawDebug] patch 失败 {tag}: {e.GetType().Name}: {e.Message}");
            }
        }

        private static MethodInfo selfGetMethod(Type t, string name) =>
            t.GetMethod(name, BindingFlags.NonPublic | BindingFlags.Static);

        private static void StateBeginPrefix(object __instance)
        {
            try
            {
                var real = RealTypeName(__instance);
                Log.LogInfo($"[DrawDebug][{Elapsed}ms] -> BEGIN {real}");
            }
            catch { }
        }

        private static void StateEndPrefix(object __instance)
        {
            try
            {
                var real = RealTypeName(__instance);
                Log.LogInfo($"[DrawDebug][{Elapsed}ms] <- END   {real}");
            }
            catch { }
        }

        // interop 包装对象的 GetType() 只返回包装类，
        // 直接走 GameAssembly 的 il2cpp 导出拿真实类名
        [System.Runtime.InteropServices.DllImport("GameAssembly.dll")]
        private static extern IntPtr il2cpp_object_get_class(IntPtr obj);
        [System.Runtime.InteropServices.DllImport("GameAssembly.dll")]
        private static extern IntPtr il2cpp_class_get_name(IntPtr klass);

        private static string RealTypeName(object instance)
        {
            var il2cppBase = instance as Il2CppInterop.Runtime.InteropTypes.Il2CppObjectBase;
            if (il2cppBase != null)
            {
                try
                {
                    var klass = il2cpp_object_get_class(il2cppBase.Pointer);
                    return System.Runtime.InteropServices.Marshal.PtrToStringAnsi(il2cpp_class_get_name(klass));
                }
                catch { }
            }
            return instance.GetType().Name;
        }

        private static void DrawCallbackPrefix(MethodBase __originalMethod)
        {
            Log.LogInfo($"[DrawDebug][{Elapsed}ms] -> 10连成功回调 {__originalMethod.Name} 进入");
        }

        private static void DccPrefix(MethodBase __originalMethod)
        {
            Log.LogInfo($"[DrawDebug][{Elapsed}ms] DCC {__originalMethod.Name}");
        }

        private static int _lastQueue = -1;
        private static void QueueCountPostfix(int __result)
        {
            try
            {
                if (__result != _lastQueue)
                {
                    _lastQueue = __result;
                    Log.LogInfo($"[DrawDebug][{Elapsed}ms] DCC QueueCount = {__result}");
                }
            }
            catch { }
        }

        private static void DrawCallbackPostfix(MethodBase __originalMethod)
        {
            Log.LogInfo($"[DrawDebug][{Elapsed}ms] <- 10连成功回调 {__originalMethod.Name} 返回");
        }

        private static Exception DrawCallbackFinalizer(Exception __exception, MethodBase __originalMethod)
        {
            if (__exception != null)
                Log.LogError($"[DrawDebug][{Elapsed}ms] !! {__originalMethod.Name} 异常: {__exception.GetType().Name}: {__exception.Message}\n{__exception.StackTrace}");
            return null;
        }
    }
}
