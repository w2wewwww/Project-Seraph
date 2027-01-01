using Seraph.OfflineHelper.Core;

namespace BepInEx
{
    internal static class Paths
    {
        internal static string GameRootPath { get; set; } = "";
    }
}

namespace HTTPComm
{
    internal static class UWRServerRequest
    {
        internal static string? BaseUri { get; set; }
    }
}

namespace Seraph.OfflineHelper
{
    internal static class HelperRuntime
    {
        internal static HelperSettings Settings = new();
    }
}
