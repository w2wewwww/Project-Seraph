using System;
using System.Collections.Generic;
using System.IO;
using System.Linq;
using System.Reflection;
using System.Runtime.Loader;

class Program
{
    const string GAME = @"E:\SteamLibrary\steamapps\common\HeavenBurnsRed";
    const BindingFlags ALL = BindingFlags.Public | BindingFlags.NonPublic | BindingFlags.Instance | BindingFlags.Static;

    static void Main()
    {
        AppDomain.CurrentDomain.AssemblyResolve += (s, e) =>
        {
            var name = new AssemblyName(e.Name).Name + ".dll";
            foreach (var dir in new[] { GAME + @"\BepInEx\core", GAME + @"\BepInEx\interop", GAME + @"\dotnet" })
            {
                var p = Path.Combine(dir, name);
                if (File.Exists(p)) return Assembly.LoadFrom(p);
            }
            return null;
        };

        var asms = new List<Assembly>();
        foreach (var f in Directory.GetFiles(GAME + @"\BepInEx\interop", "*.dll"))
        {
            try { asms.Add(Assembly.LoadFrom(f)); } catch { }
        }
        var core = Assembly.LoadFrom(GAME + @"\BepInEx\core\Il2CppInterop.Runtime.dll");
        asms.Add(core);

        var types = new List<Type>();
        foreach (var a in asms)
        {
            try { types.AddRange(a.GetTypes()); }
            catch (ReflectionTypeLoadException e) { types.AddRange(e.Types.Where(t => t != null)); }
        }

        Type Find(string full) => types.FirstOrDefault(t => t.FullName == full);
        Type FindName(string name) => types.FirstOrDefault(t => t.Name == name);

        void Dump(Type t, string label)
        {
            if (t == null) { Console.WriteLine("!! NOT FOUND " + label); return; }
            Console.WriteLine("### " + t.FullName + "  [" + t.Assembly.GetName().Name + "]  base=" + t.BaseType?.Name);
            foreach (var f in t.GetFields(ALL | BindingFlags.DeclaredOnly))
                Console.WriteLine("  FLD " + (f.IsStatic ? "static " : "") + f.FieldType.Name + " " + f.Name);
            foreach (var p in t.GetProperties(ALL | BindingFlags.DeclaredOnly))
                Console.WriteLine("  PRP " + p.PropertyType.FullName + " " + p.Name
                    + (p.CanRead ? " get" : "") + (p.CanWrite ? " set" : ""));
            foreach (var c in t.GetConstructors(ALL))
                Console.WriteLine("  CTOR (" + string.Join(", ", c.GetParameters().Select(p => p.ParameterType.Name + " " + p.Name)) + ")");
            foreach (var m in t.GetMethods(ALL | BindingFlags.DeclaredOnly))
            {
                if (m.Name.StartsWith("get_") || m.Name.StartsWith("set_") || m.Name.StartsWith("add_") || m.Name.StartsWith("remove_")) continue;
                if (m.Name == "ToString" || m.Name == "Equals" || m.Name == "GetHashCode" || m.Name == "GetType") continue;
                Console.WriteLine("  MTD " + (m.IsStatic ? "static " : "") + m.ReturnType.Name + " " + m.Name
                    + "(" + string.Join(", ", m.GetParameters().Select(p => p.ParameterType.Name + " " + p.Name)) + ")");
            }
            foreach (var op in t.GetMethods(ALL | BindingFlags.DeclaredOnly).Where(m => m.Name.StartsWith("op_")))
                Console.WriteLine("  CONV " + op.Name + " -> " + op.ReturnType.Name);
            Console.WriteLine();
        }

        Dump(Find("Lily.UIHcShopCompletePurchasePresenter"), "Lily.UIHcShopCompletePurchasePresenter");
        Dump(FindName("IUIHcShopCompletePurchasePresenter"), "IUIHcShopCompletePurchasePresenter");
        var dataT = types.FirstOrDefault(t => t.FullName != null && t.FullName.Contains("IUIHcShopCompletePurchasePresenter") && t.Name == "Data");
        Dump(dataT, "IUIHcShopCompletePurchasePresenter.Data");
        Dump(FindName("DialogUtil"), "DialogUtil");
        Dump(FindName("UIDialog"), "UIDialog");
        Dump(core.GetType("Il2CppInterop.Runtime.DelegateSupport"), "DelegateSupport");
        Dump(Find("Il2CppSystem.Action"), "Il2CppSystem.Action");

        var il2cpp = core.GetType("Il2CppInterop.Runtime.IL2CPP");
        if (il2cpp != null)
        {
            Console.WriteLine("### IL2CPP all public static helpers");
            foreach (var m in il2cpp.GetMethods(BindingFlags.Public | BindingFlags.Static))
                Console.WriteLine("  " + m.ReturnType.Name + " " + m.Name + "(" + string.Join(", ", m.GetParameters().Select(p => p.ParameterType.Name + " " + p.Name)) + ")");
        }
        Console.WriteLine();
        foreach (var n in new[] { "Il2CppInterop.Runtime.Il2CppFieldAccessor", "Il2CppInterop.Runtime.Il2CppField", "Il2CppInterop.Runtime.IL2CPPField" })
            Dump(core.GetType(n), n);
        var objBase = core.GetType("Il2CppInterop.Runtime.InteropTypes.Il2CppObjectBase");
        Dump(objBase, "Il2CppObjectBase");
    }
}