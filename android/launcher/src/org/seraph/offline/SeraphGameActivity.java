package org.seraph.offline;

import android.content.SharedPreferences;
import android.os.Bundle;
import android.util.Log;
import com.unity3d.player.UnityPlayerActivity;
import java.util.concurrent.atomic.AtomicInteger;

/** Internal Unity activity. Bootstrap is also checked during process-state restoration. */
public final class SeraphGameActivity extends UnityPlayerActivity {
    private static final AtomicInteger scopedPreferencesCalls = new AtomicInteger();
    private SdkJavaNetworkObservation sdkNetworkObservation;
    @Override
    public SharedPreferences getSharedPreferences(String name, int mode) {
        String scope = NativeBootstrap.sdkAuthScope();
        String mapped = SdkAuthScope.preferences(name, scope);
        if (SdkAuthScope.LEGACY_PREFERENCES.equals(name) && SdkAuthScope.valid(scope)) {
            int count = scopedPreferencesCalls.incrementAndGet();
            Log.i("SeraphSdk", "sdk_auth_storage_phase=scoped preference_matched=true scope_valid=true intercept_count=" +
                    count + " legacy_storage_untouched=true");
        }
        return super.getSharedPreferences(mapped, mode);
    }
    @Override
    public void onCreate(Bundle state) {
        try { NativeBootstrap.initialize(this, false); }
        catch (Exception | LinkageError error) {
            Log.e("SeraphBootstrap", "Bootstrap failed during Unity activity restoration", error);
            throw new IllegalStateException("Cannot start Unity without Seraph bootstrap", error);
        }
        super.onCreate(state);
        sdkNetworkObservation = SdkJavaNetworkObservation.start();
    }

    @Override
    protected void onDestroy() {
        if (sdkNetworkObservation != null) sdkNetworkObservation.close();
        if (isFinishing()) NativeBootstrap.cancelResources();
        super.onDestroy();
    }

}
