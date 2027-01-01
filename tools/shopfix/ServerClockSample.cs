using System;
using System.Text.Json;

namespace Seraph.ShopFix
{
    internal sealed class ServerClockSample
    {
        internal const long MinUnix = 946652400, MaxUnix = 4102412399;
        internal readonly long UnixMs, OffsetSeconds, ReceivedTicks;
        internal readonly ulong Revision;

        private ServerClockSample(long unixMs, long offset, ulong revision, long receivedTicks)
        { UnixMs = unixMs; OffsetSeconds = offset; Revision = revision; ReceivedTicks = receivedTicks; }

        internal static ServerClockSample Parse(string json, long receivedTicks)
        {
            using var document = JsonDocument.Parse(json);
            var root = document.RootElement;
            if (!root.GetProperty("ok").GetBoolean() || root.GetProperty("schemaVersion").GetInt32() != 1)
                throw new JsonException("Unsupported server clock response");
            long ms = root.GetProperty("nowUnixMs").GetInt64();
            long unix = root.GetProperty("nowUnix").GetInt64();
            long realMs = root.GetProperty("realUnixMs").GetInt64();
            long realUnix = root.GetProperty("realUnix").GetInt64();
            long offset = root.GetProperty("offsetSeconds").GetInt64();
            ulong revision = root.GetProperty("revision").GetUInt64();
            if (unix < MinUnix || unix > MaxUnix || ms / 1000 != unix || realMs <= 0 || realMs / 1000 != realUnix ||
                offset < -3162240000L || offset > 3162240000L || ms - realMs != offset * 1000)
                throw new JsonException("Invalid server clock values");
            return new ServerClockSample(ms, offset, revision, receivedTicks);
        }

        internal bool TryUnix(long ticks, long frequency, out long unix)
        {
            unix = 0;
            if (frequency <= 0 || ticks < ReceivedTicks) return false;
            double elapsed = (double)(ticks - ReceivedTicks) / frequency;
            double current = UnixMs / 1000.0 + elapsed;
            if (current < MinUnix || current >= MaxUnix + 1.0) return false;
            unix = (long)Math.Floor(current);
            return true;
        }
    }
}
