using System.IO;

namespace Doorstop
{
    public static class Entrypoint
    {
        public static void Start()
        {
            File.WriteAllText(@"E:\SteamLibrary\steamapps\common\HeavenBurnsRed\BepInEx\doorstop_test.txt",
                "entrypoint reached at " + System.DateTime.Now.ToString("HH:mm:ss"));
        }
    }
}
