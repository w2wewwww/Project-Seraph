namespace Seraph.ShopFix
{
    // Coordinates the host canvas with the game's completion flag; it does not animate the UI.
    internal sealed class DialogCloseGate
    {
        internal bool IsClosing { get; private set; }
        private double _deadline;

        internal void Open()
        {
            IsClosing = false;
            _deadline = 0;
        }

        internal bool Begin(double now, double timeout)
        {
            if (IsClosing) return false;
            IsClosing = true;
            _deadline = now + timeout;
            return true;
        }

        internal bool CanHide(bool dialogAlive, bool nativeOutFinished, double now, out bool timedOut)
        {
            timedOut = IsClosing && dialogAlive && !nativeOutFinished && now >= _deadline;
            return IsClosing && (!dialogAlive || nativeOutFinished || timedOut);
        }
    }
}
