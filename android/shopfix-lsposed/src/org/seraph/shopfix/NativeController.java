package org.seraph.shopfix;

final class NativeController {
    static native boolean arm(String packageName, String processName);
    static native boolean connect();
    static native boolean configure(String wire);
    static native boolean scope(int group, String wire);
    static native void invalidate(int group, String code);
    static native String status();
}
