package org.seraph.offline;

/** Maps only the original SDK authorization preferences into the accepted
 * isolated server's namespace. Existing preferences are never changed. */
final class SdkAuthScope {
    static final String LEGACY_PREFERENCES = "gl-payment_gamelib";

    private SdkAuthScope() {}

    static boolean valid(String scope) {
        if (scope == null || scope.length() != 64) return false;
        for (int i = 0; i < scope.length(); i++) {
            char c = scope.charAt(i);
            if (!(c >= '0' && c <= '9') && !(c >= 'a' && c <= 'f')) return false;
        }
        return true;
    }

    static String preferences(String name, String scope) {
        if (!LEGACY_PREFERENCES.equals(name) || !valid(scope)) return name;
        return "seraph_sdk_" + scope + "_gamelib";
    }
}
