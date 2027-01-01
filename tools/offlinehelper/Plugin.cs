using BepInEx;
using BepInEx.Logging;
using BepInEx.Unity.IL2CPP;
using Seraph.OfflineHelper.Core;

namespace Seraph.OfflineHelper;

[BepInPlugin("seraph.offlinehelper", "Seraph Offline Helper", OfflineHelperPlugin.HelperVersion)]
public sealed class OfflineHelperPlugin : BasePlugin
{
    internal const string HelperVersion = "0.1.6";
    private HelperPanel? _panel;
    public override void Load()
    {
        try
        {
            HelperRuntime.Initialize(Log);
            _panel = AddComponent<HelperPanel>();
            Log.LogInfo($"离线辅助 {HelperVersion} 已加载；F8 打开面板。配置支持即时重读；实际数值记录在 seraph.offlinehelper.state.json。");
        }
        catch (Exception e)
        {
            HelperRuntime.Shutdown();
            Log.LogError($"离线辅助加载失败：{e.GetType().Name}: {e.Message}");
        }
    }

    public override bool Unload()
    {
        HelperRuntime.Shutdown();
        if (_panel is not null) UnityEngine.Object.Destroy(_panel);
        return true;
    }
}
