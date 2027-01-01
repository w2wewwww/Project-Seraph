using System;
using System.Collections.Concurrent;
using System.Reflection;
using HarmonyLib;

namespace Seraph.ShopFix
{
    // Only immutable metadata is cached. Missing types remain retryable after assembly loading.
    internal static class MetadataCache
    {
        private static readonly ConcurrentDictionary<string, Type> Types =
            new ConcurrentDictionary<string, Type>(StringComparer.Ordinal);
        private static readonly ConcurrentDictionary<(Type Type, string Name, int Count), MethodInfo> Methods =
            new ConcurrentDictionary<(Type Type, string Name, int Count), MethodInfo>();

        internal static Type TypeByName(string name)
        {
            if (string.IsNullOrEmpty(name)) return null;
            if (Types.TryGetValue(name, out var cached)) return cached;

            var type = Type.GetType(name, false);
            if (type == null)
            {
                // Preserve Harmony's assembly order without enumerating every type in each DLL.
                foreach (var assembly in AccessTools.AllAssemblies())
                {
                    try { type = assembly.GetType(name, false); }
                    catch { continue; }
                    if (type != null) break;
                }
            }
            // Harmony also accepts a short type name; keep that compatibility on a miss.
            type ??= AccessTools.TypeByName(name);
            return type == null ? null : Types.GetOrAdd(name, type);
        }

        internal static MethodInfo MethodByParams(Type type, string name, int paramCount)
        {
            if (type == null) return null;
            var key = (type, name, paramCount);
            if (Methods.TryGetValue(key, out var cached)) return cached;

            var declared = AccessTools.GetDeclaredMethods(type);
            if (declared == null) return null;
            foreach (var method in declared)
                if (method.Name == name && method.GetParameters().Length == paramCount)
                    return Methods.GetOrAdd(key, method);
            return null;
        }
    }
}
