import java.io.StringWriter;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.*;
import java.util.regex.*;
import java.util.zip.*;
import com.android.tools.smali.dexlib2.dexbacked.DexBackedDexFile;
import com.android.tools.smali.dexlib2.iface.*;
import com.android.tools.smali.baksmali.BaksmaliOptions;
import com.android.tools.smali.baksmali.Adaptors.ClassDefinition;
import com.android.tools.smali.baksmali.Adaptors.MethodDefinition;
import com.android.tools.smali.baksmali.formatter.BaksmaliWriter;

/** Selected method bytecode only, with all arbitrary quoted strings redacted
 * before writing. Class fields/encoded initial values are never emitted. */
public final class InspectSdkSmali {
    private static final Set<String> SEMANTIC = new HashSet<>(Set.of(
        "GET", "POST", "PUT", "DELETE", "HEAD", "PATCH", "UTF-8", "application/json",
        "device_id", "token", "id_token", "uuid", "x_uid", "x_app_id", "entry", "result",
        "error", "code", "message", "OK", "NG", "xoauth_requestor_id", "oauth_token",
        "oauth_token_secret", "oauth_consumer_key", "oauth_callback", "gamelib_version",
        "Authorization", "X-GREE-GAMELIB", "If-None-Match", "ETag", "etag",
        "server_base_url", "serverBaseUrl", "ServerBaseUrl", "ServerBaseURL",
        "product_id", "productId", "productID", "products", "welcome", "price",
        "currency", "currency_code", "country_code", "currency_matching_type", "free_balance",
        "balance", "charge_balance", "app_id", "appId", "package_name", "platform",
        "purchase", "sku", "config", "configs", "client_app_config", "clientappconfig",
        "X-HTTP-Method-Override", "Content-Type", "Content-Length", "", "/", "\n",
        "SHA-1", "HmacSHA1", "SHA1withRSA", "RSA", "OAuth", "RSA-SHA1", "HMAC-SHA1",
        "http", "https", "://", "?key=", "?config_key=", "key",
        "&", "=", ":", "OAuth ", " ", "%", "%02X", "%02x", ", ", "\\\"",
        "1.0", "\\n", "AES", "AES/ECB/PKCS5Padding", "AES/CBC/PKCS5Padding", "SHA-256", "MD5", "skip_decryption",
        "-----BEGIN PUBLIC KEY-----\\n", "\\n-----END PUBLIC KEY-----",
        "\\n-----END PUBLIC KEY-----\\n",
        "-----BEGIN PUBLIC KEY-----", "-----END PUBLIC KEY-----"));
    private static final Pattern ROUTE = Pattern.compile("(?:/?(?:v1\\.0/)?(?:auth|payment|migration|moderate|linked|clientappconfig|client_app_config|config|clientapp)(?:/[A-Za-z0-9_./-]{1,150})?|/v1\\.0/[A-Za-z][A-Za-z0-9_./-]{0,100})(?:\\?[A-Za-z_][A-Za-z0-9_]*[=]?)?");

    private static String sanitize(String raw) {
        StringBuilder safe = new StringBuilder();
        for (String line : raw.split("\n", -1)) {
            // Parameter/debug local names are metadata and can contain arbitrary
            // app strings. Only keep protocol literals in actual instructions.
            boolean instruction = line.stripLeading().startsWith("const-string");
            int first=line.indexOf('"'), last=line.lastIndexOf('"');
            String redacted=line;
            if (first>=0) {
                String text=last>first ? line.substring(first+1,last) : "";
                boolean allowed=last>first && instruction && (SEMANTIC.contains(text) || ROUTE.matcher(text).matches());
                if (!allowed) redacted=line.substring(0,first)+"\"[redacted]\""+(last>first ? line.substring(last+1) : "");
            }
            safe.append(redacted).append('\n');
        }
        return safe.toString();
    }

    public static void main(String[] args) throws Exception {
        if (args.length<4) throw new IllegalArgumentException("APK output class-descriptor method-name...");
        Path input=Path.of(args[0]), output=Path.of(args[1]);
        Set<String> names=new HashSet<>(Arrays.asList(args).subList(3,args.length));
        if (names.contains("--keys")) {
            int position=Arrays.asList(args).indexOf("--keys");
            if (position+1>=args.length) throw new IllegalArgumentException("Missing semantic key allowlist");
            for (String key:Files.readAllLines(Path.of(args[position+1]),StandardCharsets.UTF_8)) {
                if (!key.matches("[A-Za-z_][A-Za-z0-9_.-]{0,95}")) throw new IllegalArgumentException("Invalid semantic key name");
                SEMANTIC.add(key);
            }
        }
        StringBuilder result=new StringBuilder("# Selected method-only static bytecode; arbitrary literals redacted\n");
        int count=0;
        try (ZipFile archive=new ZipFile(input.toFile())) {
            Enumeration<? extends ZipEntry> entries=archive.entries();
            while (entries.hasMoreElements()) {
                ZipEntry entry=entries.nextElement(); if (!entry.getName().endsWith(".dex")) continue;
                DexBackedDexFile dex=new DexBackedDexFile(archive.getInputStream(entry).readAllBytes(),0);
                for (int index=0;index<dex.classCount;index++) {
                    ClassDef definition=(ClassDef)dex.classSection.get(index);
                    if (!definition.getType().equals(args[2])) continue;
                    ClassDefinition context=new ClassDefinition(new BaksmaliOptions(),definition);
                    List<Object> methods=new ArrayList<>();
                    for (Object method:definition.getDirectMethods()) methods.add(method);
                    for (Object method:definition.getVirtualMethods()) methods.add(method);
                    for (Object raw:methods) {
                        Method method=(Method)raw;
                        StringBuilder signature=new StringBuilder(method.getName()).append('(');
                        for (Object parameter:method.getParameterTypes()) signature.append(parameter.toString());
                        signature.append(')').append(method.getReturnType());
                        if (!names.contains("ALL_METHODS") && !names.contains(method.getName()) && !names.contains(signature.toString())) continue;
                        if (method.getImplementation()==null) continue;
                        StringWriter memory=new StringWriter();
                        new MethodDefinition(context,method,method.getImplementation()).writeTo(new BaksmaliWriter(memory));
                        result.append("\n# ").append(definition.getType()).append("\n").append(sanitize(memory.toString()));
                        count++;
                    }
                }
            }
        }
        if (count==0) throw new IllegalArgumentException("No matching implemented methods");
        Files.createDirectories(output.toAbsolutePath().getParent());
        Files.writeString(output,result.toString(),StandardCharsets.UTF_8);
        System.out.println("selected_methods="+count+" safe_report="+output.toAbsolutePath());
    }
}
