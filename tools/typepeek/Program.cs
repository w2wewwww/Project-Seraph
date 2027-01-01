using System;
using System.Linq;

class Program
{
    static void Main(string[] args)
    {
        var asm = System.Runtime.Loader.AssemblyLoadContext.Default.LoadFromAssemblyPath(args[0]);
        var filter = args.Length > 1 ? args[1] : "";
        Type[] types;
        try
        {
            types = asm.GetTypes();
        }
        catch (System.Reflection.ReflectionTypeLoadException ex)
        {
            types = ex.Types.Where(t => t != null).ToArray();
            Console.Error.WriteLine($"[warn] {ex.Types.Length - types.Length} 个类型因依赖缺失跳过");
        }
        foreach (var t in types.Where(t => t.FullName != null && t.FullName.Contains(filter)))
            Console.WriteLine(t.FullName);
    }
}
