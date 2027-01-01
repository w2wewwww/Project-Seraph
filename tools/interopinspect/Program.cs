using System;
using System.IO;
using System.Linq;
using System.Reflection;

class Program
{
    static void Main()
    {
        var interopDir = @"E:\SteamLibrary\steamapps\common\HeavenBurnsRed\clientpatch\interop\1a63d373af6fc407\interop";
        if (!Directory.Exists(interopDir))
            interopDir = @"E:\SteamLibrary\steamapps\common\HeavenBurnsRed\BepInEx\interop";
        var outPath = @"C:\Users\Silent\Downloads\interop_pres_dump.txt";
        using var sw = new StreamWriter(outPath, false, System.Text.Encoding.UTF8);
        foreach (var dll in Directory.GetFiles(interopDir, "*.dll"))
        {
            Assembly asm;
            try { asm = Assembly.LoadFrom(dll); } catch { continue; }
            Type[] types;
            try { types = asm.GetTypes(); } catch (ReflectionTypeLoadException ex) { types = ex.Types.Where(t => t != null).ToArray(); }
            foreach (var t in types)
            {
                if (t.Name != "UIHcShopSubscriptionPresenter") continue;
                sw.WriteLine("=== " + t.FullName + " (" + Path.GetFileName(dll) + ") ===");
                sw.WriteLine("BaseType: " + t.BaseType?.FullName);
                for (var bt = t; bt != null; bt = bt.BaseType)
                {
                    sw.WriteLine("--- " + bt.FullName + " ---");
                    foreach (var m in bt.GetMethods(BindingFlags.Public | BindingFlags.NonPublic | BindingFlags.Instance | BindingFlags.DeclaredOnly))
                    {
                        try
                        {
                            var ps = string.Join(",", m.GetParameters().Select(p => p.ParameterType.Name));
                            sw.WriteLine("  " + m.Name + "(" + ps + ") static=" + m.IsStatic + " public=" + m.IsPublic);
                        }
                        catch { }
                    }
                }
            }
        }
        sw.WriteLine("DONE");
        Console.WriteLine("done -> " + outPath);
    }
}
