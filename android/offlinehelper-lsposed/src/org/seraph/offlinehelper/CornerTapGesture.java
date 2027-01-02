package org.seraph.offlinehelper;

/** Same three-release / 650 ms entry gesture as ShopFix, anchored bottom-left. */
final class CornerTapGesture {
    static final int REQUIRED_TAPS = 3;
    static final long WINDOW_MS = 650;
    private int taps;
    private long started = -1;
    private boolean geometry;
    private float left, top, right, bottom;

    void reset() { taps = 0; started = -1; }

    boolean release(float x, float y, float l, float t, float r, float b, float edge, long now) {
        if (!Float.isFinite(x) || !Float.isFinite(y) || !Float.isFinite(l) || !Float.isFinite(t)
                || !Float.isFinite(r) || !Float.isFinite(b) || !Float.isFinite(edge)
                || r <= l || b <= t || edge <= 0 || now < 0) {
            reset(); geometry = false; return false;
        }
        if (!geometry || left != l || top != t || right != r || bottom != b) {
            reset(); left = l; top = t; right = r; bottom = b; geometry = true;
        }
        if (x < l || x > Math.min(r, l + edge) || y < Math.max(t, b - edge) || y > b) {
            reset(); return false;
        }
        if (started < 0 || now < started || now - started > WINDOW_MS) { started = now; taps = 1; }
        else taps++;
        if (taps < REQUIRED_TAPS) return false;
        reset(); return true;
    }

    /** Pure helper for window-relative touch checks; delegates to existing release. */
    boolean releaseWindow(float rawX, float rawY, float originX, float originY,
                         float width, float height, float edge, long time) {
        float x = rawX - originX, y = rawY - originY;
        return release(x, y, 0, 0, width, height, edge, time);
    }
}
