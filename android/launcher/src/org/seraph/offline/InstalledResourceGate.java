package org.seraph.offline;

import android.content.Context;
import android.content.pm.ApplicationInfo;
import android.content.pm.PackageInfo;
import android.content.pm.PackageManager;
import android.content.pm.Signature;
import android.os.Build;
import android.os.Process;
import java.io.File;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.List;
import org.json.JSONArray;
import org.json.JSONObject;

/** Actual PackageManager/Context and installed-file checks before resource opt-in. */
final class InstalledResourceGate {
    static final class Result {
        final String packageName;
        final String versionName;
        final long versionCode;
        final int uid;
        final String signerSha256;
        final VerifiedZipInputs.Result inputs;

        Result(String packageName, String versionName, long versionCode, int uid,
                String signerSha256, VerifiedZipInputs.Result inputs) {
            this.packageName = packageName;
            this.versionName = versionName;
            this.versionCode = versionCode;
            this.uid = uid;
            this.signerSha256 = signerSha256;
            this.inputs = inputs;
        }
    }

    private InstalledResourceGate() {}

    @SuppressWarnings("deprecation")
    static Result verify(Context context, JSONObject fixedNativeProfile) throws Exception {
        String expectedPackage = fixedNativeProfile.getString("package");
        if (!"com.heavenburnsred.seraph".equals(expectedPackage) ||
                !expectedPackage.equals(context.getPackageName()))
            throw new IllegalStateException("resource_package_mismatch");
        int flags = Build.VERSION.SDK_INT >= 28 ? PackageManager.GET_SIGNING_CERTIFICATES : PackageManager.GET_SIGNATURES;
        PackageInfo info = context.getPackageManager().getPackageInfo(expectedPackage, flags);
        ApplicationInfo installed = info.applicationInfo;
        ApplicationInfo current = context.getApplicationInfo();
        if (!expectedPackage.equals(info.packageName) || installed == null || current == null ||
                installed.uid != Process.myUid() || current.uid != installed.uid ||
                !expectedPackage.equals(installed.packageName) || !expectedPackage.equals(current.packageName) ||
                installed.sourceDir == null || !installed.sourceDir.equals(current.sourceDir))
            throw new IllegalStateException("resource_context_identity_mismatch");
        long versionCode = Build.VERSION.SDK_INT >= 28 ? info.getLongVersionCode() : info.versionCode;
        Signature[] signers;
        if (Build.VERSION.SDK_INT >= 28) {
            if (info.signingInfo == null || info.signingInfo.hasMultipleSigners())
                throw new IllegalStateException("resource_current_signer_unavailable");
            signers = info.signingInfo.getApkContentsSigners();
        } else signers = info.signatures;
        if (signers == null || signers.length != 1 || signers[0] == null)
            throw new IllegalStateException("resource_single_current_signer_required");
        String signer = VerifiedZipInputs.digestHex(MessageDigest.getInstance("SHA-256").digest(signers[0].toByteArray()));
        String expectedSigner = fixedNativeProfile.getString("signerSha256");
        if (!VerifiedZipInputs.lowerHex64(expectedSigner) || !expectedSigner.equals(signer))
            throw new IllegalStateException("resource_signer_mismatch");
        List<File> apks = new ArrayList<>();
        apks.add(new File(installed.sourceDir));
        if (installed.splitSourceDirs != null) {
            for (String split : installed.splitSourceDirs) {
                if (split == null) throw new IllegalStateException("resource_split_path_missing");
                apks.add(new File(split));
            }
        }
        JSONArray definitions = fixedNativeProfile.getJSONArray("inputs");
        if (definitions.length() == 0 || definitions.length() > 8)
            throw new IllegalStateException("resource_fixed_inputs_invalid");
        VerifiedZipInputs.Input[] inputs = new VerifiedZipInputs.Input[definitions.length()];
        for (int i = 0; i < inputs.length; i++) {
            JSONObject definition = definitions.getJSONObject(i);
            inputs[i] = new VerifiedZipInputs.Input(definition.getString("label"), definition.getString("member"),
                    definition.getLong("bytes"), definition.getString("sha256"), definition.getBoolean("stored"));
        }
        VerifiedZipInputs.Result verified = VerifiedZipInputs.verify(apks, inputs);
        // Only the actual current signer and actual full-file results leave
        // this verifier. No profile boolean, secret or unrelated Map is read.
        return new Result(info.packageName, info.versionName, versionCode, installed.uid, signer, verified);
    }
}
