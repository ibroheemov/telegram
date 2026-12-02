package org.telegram.jamgram;

public final class JamgramConfig {

    // Set by the jamgramBaseUrl Gradle property; the default is the production server.
    public static final String BASE_URL = org.telegram.messenger.BuildConfig.JAMGRAM_BASE_URL;

    private JamgramConfig() {
    }

    public static String wsUrl() {
        return BASE_URL.replaceFirst("^http", "ws") + "/v1/ws";
    }
}
