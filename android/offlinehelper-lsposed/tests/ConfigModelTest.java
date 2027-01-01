package org.seraph.offlinehelper;

import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Paths;
import java.util.Base64;
import java.io.ByteArrayInputStream;
import javax.xml.parsers.DocumentBuilderFactory;

public final class ConfigModelTest {
    private static int checks;
    private static void check(boolean value) { checks++; if (!value) throw new AssertionError("check " + checks); }
    private static boolean accepted(String text) { try { ConfigModel.decode(text); return true; } catch (RuntimeException error) { return false; } }
    private static boolean preferenceAccepted(String text) { try { ConfigModel.fromPreferenceValue(text); return true; } catch (RuntimeException error) { return false; } }
    public static void main(String[] args) throws Exception {
        if (args.length > 0) {
            for (String file : args) System.out.println(accepted(new String(Files.readAllBytes(Paths.get(file)), StandardCharsets.UTF_8)) ? "ACCEPT" : "REJECT");
            return;
        }
        ConfigModel model = new ConfigModel(); check(!model.enabled && !model.stats && model.sp == 0);
        check(ConfigModel.decode(model.encode()).origin.equals("http://127.0.0.1:18443"));
        ConfigModel.Row row = new ConfigModel.Row(); row.deck = 23; row.position = 5; row.id = Long.MAX_VALUE; row.enabled = true;
        row.values[0] = row.values[1] = 10000000; for (int i = 2; i < 8; i++) row.values[i] = 1000000;
        model.rows.add(row); model.enabled = true; model.sp = 2;
        ConfigModel decoded = ConfigModel.decode(model.encode()); check(decoded.rows.get(0).id == Long.MAX_VALUE && decoded.sp == 2);
        String stored = model.preferenceValue();
        check(stored.indexOf('\n') < 0);
        ConfigModel preference = ConfigModel.fromPreferenceValue(stored);
        check(preference.rows.get(0).id == Long.MAX_VALUE && preference.enabled && preference.sp == 2);
        String xml = "<map><string name='config'>" + stored + "    </string></map>";
        String parsed = DocumentBuilderFactory.newInstance().newDocumentBuilder()
                .parse(new ByteArrayInputStream(xml.getBytes(StandardCharsets.UTF_8)))
                .getElementsByTagName("string").item(0).getTextContent();
        check(ConfigModel.fromPreferenceValue(parsed).rows.get(0).id == Long.MAX_VALUE);
        check(ConfigModel.fromPreferenceValue(model.encode() + "    ").encode().equals(model.encode()));
        check(ConfigModel.fromPreferenceValue(model.encode()).encode().equals(model.encode()));
        check(!accepted(model.encode() + "    "));
        check(!preferenceAccepted(model.encode().substring(0, model.encode().length() - 1) + "    "));
        check(!preferenceAccepted("SERAPH-OH-PREF/1:!"));
        check(!preferenceAccepted("SERAPH-OH-PREF/1:"));
        check(!preferenceAccepted("SERAPH-OH-PREF/1:" + Base64.getEncoder().encodeToString("SERAPH-OH/2\n".getBytes(StandardCharsets.US_ASCII))));
        check(!preferenceAccepted("SERAPH-OH-PREF/1:" + Base64.getEncoder().encodeToString(new byte[]{(byte) 0xff})));
        check(!preferenceAccepted("SERAPH-OH-PREF/1:" + Base64.getEncoder().encodeToString(new byte[65537])));
        check(!preferenceAccepted(new String(new char[90001]).replace('\0', 'A')));
        check(ConfigModel.localOrigin("HTTP://LOCALHOST/path").equals("http://localhost:80"));
        check(ConfigModel.localOrigin("https://[::1]:00443/x").equals("https://[::1]:443"));
        check(ConfigModel.localOrigin("http://127.0.0.1@official.example").isEmpty());
        check(ConfigModel.localOrigin("http://localhost:0").isEmpty());
        check(ConfigModel.localOrigin("http://localhost/?x=1").isEmpty());
        check(ConfigModel.localOrigin("http://localhost:\n").isEmpty());
        check(!accepted(model.encode().replace("sp=2", "sp=3")));
        check(!accepted(model.encode() + "enabled=1\n"));
        check(!accepted(model.encode() + "unknown=0\n"));
        check(!accepted(model.encode().replace("power=1500", "power=2147483648")));
        check(!accepted(model.encode().replace("endurance=1500", "endurance=+1")));
        model.disableAll(); check(!model.enabled && !model.stats && model.sp == 0);
        check(model.rows.size() == 1 && model.rows.get(0).id == Long.MAX_VALUE);
        System.out.println("java checks: " + checks + " passed (host, no Android UI)");
    }
}
