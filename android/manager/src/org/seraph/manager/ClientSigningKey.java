package org.seraph.manager;

import android.content.Context;
import android.security.keystore.KeyProtection;
import android.security.keystore.KeyProperties;
import java.io.ByteArrayInputStream;
import java.io.File;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.Signature;
import java.security.cert.X509Certificate;
import java.security.interfaces.RSAKey;
import java.util.Arrays;
import java.util.Collections;
import com.android.apksig.ApkSigner;
import com.android.apksig.ApkVerifier;
import org.seraph.offline.updates.UpdateContract;

/** The existing signing identity is imported once, then used through Android Keystore handles. */
final class ClientSigningKey {
    private static final String ALIAS = "seraph-client-signing-v1";
    private final String expected;
    ClientSigningKey(Context context) throws Exception { expected = new UpdateRegistry(context).signer; }
    private KeyStore store() throws Exception { KeyStore store = KeyStore.getInstance("AndroidKeyStore"); store.load(null); return store; }
    private KeyStore.PrivateKeyEntry entry() throws Exception {
        KeyStore.Entry entry = store().getEntry(ALIAS, null);
        UpdateContract.require(entry instanceof KeyStore.PrivateKeyEntry, "client_signing_key_setup_required");
        KeyStore.PrivateKeyEntry result = (KeyStore.PrivateKeyEntry) entry;
        UpdateContract.require(expected.equals(UpdateContract.sha256(result.getCertificate().getEncoded())), "client_signing_identity_mismatch");
        return result;
    }
    boolean ready() throws Exception { if (!store().containsAlias(ALIAS)) return false; entry(); return true; }
    void importPkcs12(byte[] bytes, char[] password) throws Exception {
        try {
            UpdateContract.require(bytes.length > 0 && bytes.length <= 65536, "client_signing_import_size");
            KeyStore input = KeyStore.getInstance("PKCS12"); input.load(new ByteArrayInputStream(bytes), password);
            PrivateKey key = null; X509Certificate certificate = null;
            java.util.Enumeration<String> names = input.aliases();
            while (names.hasMoreElements()) {
                String name = names.nextElement(); if (!input.isKeyEntry(name)) continue;
                X509Certificate candidate = (X509Certificate) input.getCertificate(name);
                if (!expected.equals(UpdateContract.sha256(candidate.getEncoded()))) continue;
                UpdateContract.require(key == null, "client_signing_import_ambiguous");
                key = (PrivateKey) input.getKey(name, password); certificate = candidate;
            }
            UpdateContract.require(key instanceof RSAKey && ((RSAKey) key).getModulus().bitLength() >= 2048 && certificate != null,
                    "client_signing_existing_identity_required");
            // Reject a certificate paired with an unrelated key before changing the persistent alias.
            byte[] probe = new byte[32]; new java.security.SecureRandom().nextBytes(probe);
            Signature signer = Signature.getInstance("SHA256withRSA"); signer.initSign(key); signer.update(probe);
            Signature verifier = Signature.getInstance("SHA256withRSA"); verifier.initVerify(certificate); verifier.update(probe);
            UpdateContract.require(verifier.verify(signer.sign()), "client_signing_import_key_mismatch");
            KeyProtection protection = new KeyProtection.Builder(KeyProperties.PURPOSE_SIGN)
                    .setDigests(KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_SHA512)
                    .setSignaturePaddings(KeyProperties.SIGNATURE_PADDING_RSA_PKCS1).setUserAuthenticationRequired(false).build();
            store().setEntry(ALIAS, new KeyStore.PrivateKeyEntry(key, new java.security.cert.Certificate[]{certificate}), protection);
            verifyProbe(probe);
        } finally { Arrays.fill(password, '\0'); Arrays.fill(bytes, (byte) 0); }
    }
    private void verifyProbe(byte[] probe) throws Exception {
        KeyStore.PrivateKeyEntry entry = entry(); byte[] signature = sign(probe);
        Signature verifier = Signature.getInstance("SHA256withRSA"); verifier.initVerify(entry.getCertificate()); verifier.update(probe);
        UpdateContract.require(verifier.verify(signature), "client_signing_keystore_probe");
    }
    byte[] certificate() throws Exception { return entry().getCertificate().getEncoded(); }
    byte[] sign(byte[] bytes) throws Exception {
        UpdateContract.require(bytes.length > 0 && bytes.length <= 8 * 1024 * 1024, "client_signing_manifest_size");
        Signature signer = Signature.getInstance("SHA256withRSA"); signer.initSign(entry().getPrivateKey()); signer.update(bytes); return signer.sign();
    }
    void signApk(File source, File target) throws Exception {
        UpdateContract.require(!target.exists() && !source.getCanonicalFile().equals(target.getCanonicalFile()), "client_signing_apk_destination");
        KeyStore.PrivateKeyEntry entry = entry(); X509Certificate certificate = (X509Certificate) entry.getCertificate();
        ApkSigner.SignerConfig signer = new ApkSigner.SignerConfig.Builder("seraph", entry.getPrivateKey(), Collections.singletonList(certificate)).build();
        new ApkSigner.Builder(Collections.singletonList(signer)).setInputApk(source).setOutputApk(target).setMinSdkVersion(24)
                .setV1SigningEnabled(false).setV2SigningEnabled(true).setV3SigningEnabled(true).setV4SigningEnabled(false)
                .setOtherSignersSignaturesPreserved(false).setDebuggableApkPermitted(false)
                .setAlignmentPreserved(true).setLibraryPageAlignmentBytes(16384).build().sign();
        android.system.Os.chmod(target.getAbsolutePath(), 0600);
        ApkVerifier.Result result = new ApkVerifier.Builder(target).setMinCheckedPlatformVersion(24).build().verify();
        UpdateContract.require(result.isVerified() && result.getSignerCertificates().size() == 1 &&
                expected.equals(UpdateContract.sha256(result.getSignerCertificates().get(0).getEncoded())), "client_signing_apk_verify");
    }
}
