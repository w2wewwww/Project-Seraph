import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.security.KeyStore;
import java.security.PrivateKey;
import java.security.Signature;
import java.security.cert.X509Certificate;
import java.security.interfaces.RSAKey;
import java.util.Arrays;

/** Signs exact update bytes with the existing APK identity. Never logs key material. */
public final class SignUpdate {
    public static void main(String[] args) throws Exception {
        if (args.length != 6) throw new IllegalArgumentException("keystore password-file alias input signature certificate");
        char[] password = new String(Files.readAllBytes(Paths.get(args[1])), java.nio.charset.StandardCharsets.UTF_8).trim().toCharArray();
        try {
            KeyStore store = KeyStore.getInstance("PKCS12");
            try (java.io.InputStream input = Files.newInputStream(Paths.get(args[0]))) { store.load(input, password); }
            PrivateKey key = (PrivateKey) store.getKey(args[2], password);
            X509Certificate certificate = (X509Certificate) store.getCertificate(args[2]);
            if (!(key instanceof RSAKey) || ((RSAKey) key).getModulus().bitLength() < 2048)
                throw new IllegalArgumentException("RSA signing identity required");
            Path source = Paths.get(args[3]);
            if (Files.size(source) < 1 || Files.size(source) > 8 * 1024 * 1024) throw new IllegalArgumentException("manifest size");
            Signature signer = Signature.getInstance("SHA256withRSA"); signer.initSign(key); signer.update(Files.readAllBytes(source));
            Files.write(Paths.get(args[4]), signer.sign()); Files.write(Paths.get(args[5]), certificate.getEncoded());
        } finally { Arrays.fill(password, '\0'); }
    }
}
