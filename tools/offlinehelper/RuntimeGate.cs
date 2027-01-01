using BepInEx;
using Seraph.OfflineHelper.Core;

namespace Seraph.OfflineHelper;

internal static class RuntimeGate
{
    internal static string Reason { get; private set; } = "正在检查离线环境";
    private static LocalProfile _profile;
    private static string? _lastRuntime;
    private static bool _local;
    private static DateTime _nextProfileRead;

    internal static void Initialize()
    {
        // Hook groups check their own interfaces; client updates do not disable the helper.
        _profile = default;
        _lastRuntime = null;
        _local = false;
        _nextProfileRead = DateTime.MinValue;
        Reason = "等待本地服务环境";
    }

    internal static bool Allowed
    {
        get
        {
            if (!HelperRuntime.Settings.Enabled) return false;
            try
            {
                string? actual = HTTPComm.UWRServerRequest.BaseUri;
                // Always inspect the effective runtime origin, even between UI ticks.
                if (!string.Equals(actual, _lastRuntime, StringComparison.Ordinal))
                {
                    _lastRuntime = actual;
                    _local = OfflinePolicy.Allows(_profile, actual);
                }
                return _local;
            }
            catch { _local = false; return false; }
        }
    }

    internal static void Tick()
    {
        var now = DateTime.UtcNow;
        if (now >= _nextProfileRead)
        {
            _nextProfileRead = now.AddMilliseconds(500);
            try
            {
                _profile = OfflinePolicy.ParseProfile(File.ReadAllText(Path.Combine(Paths.GameRootPath, "clientpatch", "clientpatch.toml")));
            }
            catch { _profile = default; }
            _lastRuntime = null;
            _local = false;
        }
        Reason = !HelperRuntime.Settings.Enabled ? "辅助总开关已关闭" :
            Allowed ? "已核实本地离线服务" : "未核实本地离线服务，功能不生效";
    }

}
