package org.telegram.jamgram;

import com.google.gson.JsonElement;
import com.google.gson.JsonObject;
import com.google.gson.JsonParser;

import org.telegram.tgnet.TLRPC;

import java.io.IOException;
import java.util.Locale;
import java.util.concurrent.TimeUnit;

import okhttp3.MediaType;
import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.RequestBody;
import okhttp3.Response;

/** Blocking REST client for the Jamgram server. Call from a background thread. */
public final class JamgramApi {

    public static final class ApiException extends Exception {
        public final int status;
        public final String code;

        public ApiException(int status, String code, String message) {
            super(message);
            this.status = status;
            this.code = code;
        }

        public TLRPC.TL_error toTlError() {
            TLRPC.TL_error error = new TLRPC.TL_error();
            error.code = status > 0 ? status : 500;
            error.text = tlErrorText(status, code);
            return error;
        }
    }

    private static final MediaType JSON = MediaType.get("application/json; charset=utf-8");
    private static final OkHttpClient CLIENT = new OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(20, TimeUnit.SECONDS)
            .writeTimeout(20, TimeUnit.SECONDS)
            .build();
    private static final OkHttpClient MEDIA_CLIENT = CLIENT.newBuilder()
            .readTimeout(120, TimeUnit.SECONDS)
            .writeTimeout(120, TimeUnit.SECONDS)
            .build();
    private static final Object REFRESH_LOCK = new Object();

    private JamgramApi() {
    }

    private static String tlErrorText(int status, String code) {
        switch (code == null ? "" : code) {
            case "invalid_code":
                return "PHONE_CODE_INVALID";
            case "invalid_email":
                return "PHONE_NUMBER_INVALID";
            case "too_many_requests":
            case "too_many_attempts":
                return "FLOOD_WAIT_60";
            case "username_taken":
                return "USERNAME_OCCUPIED";
            case "invalid_username":
                return "USERNAME_INVALID";
            case "user_not_found":
                return "USER_ID_INVALID";
            case "message_not_modified":
                return "MESSAGE_NOT_MODIFIED";
            case "message_not_found":
                return "MESSAGE_ID_INVALID";
            case "not_a_member":
            case "chat_not_found":
                return "CHAT_ID_INVALID";
            case "forbidden":
                return "CHAT_ADMIN_REQUIRED";
            case "already_member":
                return "USER_ALREADY_PARTICIPANT";
            case "group_full":
                return "USERS_TOO_MUCH";
            case "too_few_users":
                return "USERS_TOO_FEW";
            case "invalid_title":
                return "CHAT_TITLE_EMPTY";
            case "unauthorized":
                return "AUTH_KEY_UNREGISTERED";
            case "network":
                return "NETWORK_ERROR";
            default:
                return code == null || code.isEmpty() ? "INTERNAL" : code.toUpperCase(Locale.US);
        }
    }

    public static JsonObject get(String path, boolean authed) throws ApiException {
        return execute("GET", path, null, authed);
    }

    public static JsonObject post(String path, JsonObject body, boolean authed) throws ApiException {
        return execute("POST", path, body == null ? new JsonObject() : body, authed);
    }

    public static JsonObject put(String path, JsonObject body, boolean authed) throws ApiException {
        return execute("PUT", path, body, authed);
    }

    public static JsonObject patch(String path, JsonObject body, boolean authed) throws ApiException {
        return execute("PATCH", path, body, authed);
    }

    public static JsonObject delete(String path, boolean authed) throws ApiException {
        return execute("DELETE", path, null, authed);
    }

    private static JsonObject execute(String method, String path, JsonObject body, boolean authed) throws ApiException {
        String token = authed ? freshAccessToken() : null;
        try {
            return once(method, path, body, token);
        } catch (ApiException e) {
            if (authed && e.status == 401 && refresh()) {
                return once(method, path, body, JamgramSession.accessToken());
            }
            throw e;
        }
    }

    /** Uploads a body that can be read more than once (raw bytes or a file) and returns the JSON answer. */
    public static JsonObject postBody(String path, RequestBody body) throws ApiException {
        try {
            return parseJson(rawOnce("POST", path, body, freshAccessToken()));
        } catch (ApiException e) {
            if (e.status == 401 && refresh()) {
                return parseJson(rawOnce("POST", path, body, JamgramSession.accessToken()));
            }
            throw e;
        }
    }

    public static JsonObject postBytes(String path, byte[] data) throws ApiException {
        return postBody(path, RequestBody.create(data, MediaType.get("application/octet-stream")));
    }

    /** Downloads a byte range; an empty result means the range starts past the end of the file. */
    public static byte[] getRange(String path, long offset, int length) throws ApiException {
        String range = "bytes=" + offset + "-" + (offset + length - 1);
        try {
            return rawOnce("GET", path, null, freshAccessToken(), range);
        } catch (ApiException e) {
            if (e.status == 416) {
                return new byte[0];
            }
            if (e.status == 401 && refresh()) {
                return rawOnce("GET", path, null, JamgramSession.accessToken(), range);
            }
            throw e;
        }
    }

    /** Downloads a binary body (a photo). */
    public static byte[] getBytes(String path) throws ApiException {
        try {
            return rawOnce("GET", path, null, freshAccessToken());
        } catch (ApiException e) {
            if (e.status == 401 && refresh()) {
                return rawOnce("GET", path, null, JamgramSession.accessToken());
            }
            throw e;
        }
    }

    /** Returns a valid access token, refreshing it first if it is about to expire. */
    public static String freshAccessToken() throws ApiException {
        String token = JamgramSession.accessToken();
        if (token == null) {
            throw new ApiException(401, "unauthorized", "not logged in");
        }
        if (JamgramSession.accessExpiresAt() - System.currentTimeMillis() < 30_000 && JamgramSession.refreshToken() != null) {
            refresh();
            token = JamgramSession.accessToken();
            if (token == null) {
                throw new ApiException(401, "unauthorized", "session expired");
            }
        }
        return token;
    }

    private static boolean refresh() {
        synchronized (REFRESH_LOCK) {
            String refresh = JamgramSession.refreshToken();
            if (refresh == null) {
                return false;
            }
            JsonObject body = new JsonObject();
            body.addProperty("refresh_token", refresh);
            try {
                JsonObject res = once("POST", "/v1/auth/refresh", body, null);
                JamgramSession.saveTokens(res.get("access_token").getAsString(), res.get("refresh_token").getAsString(), res.get("expires_in").getAsInt());
                return true;
            } catch (ApiException e) {
                if (e.status == 401) {
                    JamgramSession.clear();
                }
                return false;
            }
        }
    }

    private static JsonObject once(String method, String path, JsonObject body, String token) throws ApiException {
        return parseJson(rawOnce(method, path, body == null ? null : RequestBody.create(body.toString(), JSON), token));
    }

    private static JsonObject parseJson(byte[] raw) throws ApiException {
        try {
            String text = new String(raw, java.nio.charset.StandardCharsets.UTF_8);
            if (!text.isEmpty()) {
                JsonElement el = JsonParser.parseString(text);
                if (el.isJsonObject()) {
                    return el.getAsJsonObject();
                }
            }
            return new JsonObject();
        } catch (com.google.gson.JsonParseException e) {
            throw new ApiException(-1, "bad_response", String.valueOf(e.getMessage()));
        }
    }

    private static byte[] rawOnce(String method, String path, RequestBody body, String token) throws ApiException {
        return rawOnce(method, path, body, token, null);
    }

    private static byte[] rawOnce(String method, String path, RequestBody body, String token, String range) throws ApiException {
        Request.Builder rb = new Request.Builder().url(JamgramConfig.BASE_URL + path);
        if (token != null) {
            rb.header("Authorization", "Bearer " + token);
        }
        if (range != null) {
            rb.header("Range", range);
        }
        boolean binary = body != null && !JSON.equals(body.contentType()) || path.startsWith("/v1/media/");
        rb.method(method, body);
        try (Response resp = (binary ? MEDIA_CLIENT : CLIENT).newCall(rb.build()).execute()) {
            byte[] data = resp.body() == null ? new byte[0] : resp.body().bytes();
            if (!resp.isSuccessful()) {
                JsonObject err = null;
                try {
                    JsonObject json = parseJson(data);
                    err = json.has("error") && json.get("error").isJsonObject() ? json.getAsJsonObject("error") : null;
                } catch (ApiException ignored) {
                    // an error page that is not JSON falls back to the HTTP status
                }
                String code = err != null && err.has("code") ? err.get("code").getAsString() : "http_" + resp.code();
                String msg = err != null && err.has("message") ? err.get("message").getAsString() : "request failed";
                throw new ApiException(resp.code(), code, msg);
            }
            return data;
        } catch (IOException e) {
            throw new ApiException(-1, "network", String.valueOf(e.getMessage()));
        }
    }
}
