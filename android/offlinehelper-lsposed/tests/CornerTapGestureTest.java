package org.seraph.offlinehelper;

/** Pure gesture policy checks; no Android views, storage writes, or gameplay. */
public final class CornerTapGestureTest {
    private static int checks;
    private static void check(boolean value) { checks++; if (!value) throw new AssertionError("corner gesture check " + checks); }
    private static boolean tap(CornerTapGesture gesture, float x, float y, long time) {
        return gesture.release(x, y, 0, 0, 1000, 600, 96, time);
    }
    public static void main(String[] args) {
        CornerTapGesture g = new CornerTapGesture();
        check(!tap(g, 30, 580, 1000)); check(!tap(g, 30, 580, 1100)); check(tap(g, 30, 580, 1200));
        check(!tap(g, 30, 580, 1250)); check(!tap(g, 30, 580, 1300)); check(tap(g, 30, 580, 1400));
        g.reset(); check(!tap(g, 30, 20, 2000)); check(!tap(g, 30, 20, 2100)); check(!tap(g, 30, 20, 2200));
        check(!tap(g, 970, 580, 2300)); check(!tap(g, 970, 580, 2400)); check(!tap(g, 970, 580, 2500));
        g.reset(); check(!tap(g, 30, 580, 3000)); check(!tap(g, 30, 580, 3100)); check(!tap(g, 500, 580, 3200));
        check(!tap(g, 30, 580, 3300)); check(!tap(g, 30, 580, 3400)); check(tap(g, 30, 580, 3500));
        g.reset(); check(!tap(g, 30, 580, 4000)); check(!tap(g, 30, 580, 4100)); check(!tap(g, 30, 580, 4651));
        check(!tap(g, 30, 580, 4700)); check(tap(g, 30, 580, 4800));
        g.reset(); check(!tap(g, 96, 504, 5000)); check(!tap(g, 96, 504, 5200)); check(tap(g, 96, 504, 5650));
        g.reset(); check(!tap(g, 30, 580, 6000)); check(!tap(g, 30, 580, 6100)); g.reset();
        check(!tap(g, 30, 580, 6200)); check(!tap(g, 30, 580, 6300)); check(tap(g, 30, 580, 6400));
        g.reset(); check(!tap(g, 30, 580, 7000)); check(!tap(g, 30, 580, 7100));
        check(!g.release(30, 980, 0, 0, 600, 1000, 96, 7200));
        check(!g.release(30, 980, 0, 0, 600, 1000, 96, 7300)); check(g.release(30, 980, 0, 0, 600, 1000, 96, 7400));
        g.reset(); check(!g.release(55, 870, 40, 30, 1800, 900, 96, 8000));
        check(!g.release(55, 870, 40, 30, 1800, 900, 96, 8100)); check(g.release(55, 870, 40, 30, 1800, 900, 96, 8200));
        g.reset(); check(!tap(g, 30, 580, 9000)); check(!tap(g, 30, 580, 9100)); check(!tap(g, Float.NaN, 580, 9200));
        check(!tap(g, 30, 580, 9300)); check(!tap(g, 30, 580, 9400)); check(tap(g, 30, 580, 9500));
        g.reset(); check(!tap(g, 30, 580, 0)); check(!tap(g, 30, 580, 100)); check(tap(g, 30, 580, 200));
        g.reset(); check(!tap(g, 30, 580, 10000)); check(!tap(g, 30, 580, 9900)); check(!tap(g, 30, 580, 10050)); check(tap(g, 30, 580, 10100));
        check(!g.release(0, 0, 0, 0, 0, 0, 96, 11000)); check(!tap(g, -1, 580, 11100)); check(!tap(g, 30, 601, 11200));

        // Navigation bar bottom edge not excluded; window offset freeform; reset on resize.
        g.reset();
        check(!g.releaseWindow(30, 580, 0, 0, 1000, 600, 96, 12000));
        check(!g.releaseWindow(30, 580, 0, 0, 1000, 600, 96, 12100));
        check(g.releaseWindow(30, 580, 0, 0, 1000, 600, 96, 12200));
        g.reset();
        check(!g.releaseWindow(55, 870, 40, 30, 1800, 900, 96, 13000));
        check(!g.releaseWindow(55, 870, 40, 30, 1800, 900, 96, 13100));
        check(g.releaseWindow(55, 870, 40, 30, 1800, 900, 96, 13200));
        g.reset();
        check(!tap(g, 30, 580, 14000));
        check(!g.release(30, 580, 100, 20, 1100, 620, 96, 14100));
        check(!tap(g, 30, 580, 14200));
        g.reset(); check(!tap(g, 30, 580, 15000));

        System.out.println("bottom-left corner gesture checks: " + checks + " passed; no gameplay or settings touched");
    }
}
