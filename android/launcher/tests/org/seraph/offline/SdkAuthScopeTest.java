package org.seraph.offline;

public final class SdkAuthScopeTest {
    private static int checks;
    private static void require(boolean value) {
        checks++;
        if (!value) throw new AssertionError("SDK authorization namespace boundary failed");
    }
    private static String repeat(char c, int count) {
        StringBuilder result = new StringBuilder();
        for (int i = 0; i < count; i++) result.append(c);
        return result.toString();
    }
    public static void main(String[] args) {
        String scope = repeat('a', 64);
        String legacy = SdkAuthScope.LEGACY_PREFERENCES;
        require(SdkAuthScope.valid(scope));
        require(SdkAuthScope.valid(repeat('0', 64)));
        require(!SdkAuthScope.valid(null));
        require(!SdkAuthScope.valid(""));
        require(!SdkAuthScope.valid(repeat('a', 63)));
        require(!SdkAuthScope.valid(repeat('a', 65)));
        require(!SdkAuthScope.valid(repeat('A', 64)));
        require(!SdkAuthScope.valid(repeat('g', 64)));
        require(!SdkAuthScope.valid("../" + repeat('a', 61)));
        String mapped = SdkAuthScope.preferences(legacy, scope);
        require(mapped.equals("seraph_sdk_" + scope + "_gamelib"));
        require(!mapped.equals(SdkAuthScope.preferences(legacy, repeat('b', 64))));
        for (String other : new String[]{"game_saves", "gl-payment_gamelib_backup", "xgl-payment_gamelib",
                "seraph_sdk_" + scope + "_gamelib", "", null}) {
            require(SdkAuthScope.preferences(other, scope) == other);
        }
        require(SdkAuthScope.preferences(legacy, "") == legacy);
        require(SdkAuthScope.preferences(legacy, null) == legacy);
        System.out.println("SDK authorization namespace checks=" + checks);
    }
}
