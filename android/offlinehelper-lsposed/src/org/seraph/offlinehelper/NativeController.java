package org.seraph.offlinehelper;

/** Called only inside the scoped game process; JNI never reads Unity objects from Java threads. */
final class NativeController {
    private NativeController() { }
    static native boolean arm(String packageName, String processName);
    static native boolean configure(String serialized);
    static native String status();
    static native void pause(boolean paused);
    static native void requestCapture(int deck);
    static native String captured(int deck);
}
