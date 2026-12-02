package org.telegram.jamgram;

import android.util.Log;

import com.google.gson.JsonObject;
import com.google.gson.JsonParser;

import org.telegram.messenger.AccountInstance;
import org.telegram.messenger.ApplicationLoader;
import org.telegram.messenger.UserConfig;
import org.telegram.messenger.Utilities;
import org.telegram.tgnet.ConnectionsManager;
import org.telegram.tgnet.TLRPC;

import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;

/** Keeps one WebSocket to the server and feeds pushed events into the Telegram update pipeline. */
public final class JamgramRealtime {

    private static final String TAG = "JamgramRealtime";
    private static final OkHttpClient CLIENT = new OkHttpClient.Builder()
            .pingInterval(20, TimeUnit.SECONDS)
            .build();
    private static final ScheduledExecutorService EXEC = Executors.newSingleThreadScheduledExecutor();

    private static WebSocket socket;
    private static boolean connecting;
    private static int attempt;
    private static int account;
    private static int state = ConnectionsManager.ConnectionStateConnecting;

    private JamgramRealtime() {
    }

    /** The state the UI shows: connected, connecting, or waiting for the network. Signed-out users always read as connected. */
    public static synchronized int connectionState() {
        return JamgramSession.isLoggedIn() ? state : ConnectionsManager.ConnectionStateConnected;
    }

    private static void setState(int newState) {
        int changedTo;
        synchronized (JamgramRealtime.class) {
            if (state == newState) {
                return;
            }
            state = newState;
            changedTo = newState;
        }
        ConnectionsManager.onConnectionStateChanged(changedTo, account);
    }

    private static int disconnectedState() {
        return ApplicationLoader.isNetworkOnline() ? ConnectionsManager.ConnectionStateConnecting : ConnectionsManager.ConnectionStateWaitingForNetwork;
    }

    /** Called when a push arrives while the app is not running: start the process and reconnect, which then syncs. */
    public static void wakeAndSync() {
        ApplicationLoader.postInitApplication();
        ensureConnected(UserConfig.selectedAccount);
    }

    /** Idempotent: connects when logged in and not already connected or connecting. */
    public static synchronized void ensureConnected(int currentAccount) {
        if (!JamgramSession.isLoggedIn() || socket != null || connecting) {
            return;
        }
        account = currentAccount;
        connecting = true;
        EXEC.execute(() -> {
            setState(disconnectedState());
            connect();
        });
    }

    public static synchronized void stop() {
        connecting = false;
        if (socket != null) {
            socket.close(1000, "logout");
            socket = null;
        }
    }

    private static void connect() {
        String token;
        try {
            token = JamgramApi.freshAccessToken();
        } catch (JamgramApi.ApiException e) {
            synchronized (JamgramRealtime.class) {
                connecting = false;
            }
            if (e.status != 401) {
                setState(disconnectedState());
                scheduleReconnect();
            }
            return;
        }
        Request req = new Request.Builder().url(JamgramConfig.wsUrl()).header("Authorization", "Bearer " + token).build();
        WebSocket ws = CLIENT.newWebSocket(req, new Listener());
        synchronized (JamgramRealtime.class) {
            socket = ws;
            connecting = false;
        }
    }

    private static void scheduleReconnect() {
        long delay = Math.min(30, 1L << Math.min(attempt++, 5));
        EXEC.schedule(() -> {
            synchronized (JamgramRealtime.class) {
                if (!JamgramSession.isLoggedIn() || socket != null || connecting) {
                    return;
                }
                connecting = true;
            }
            connect();
        }, delay, TimeUnit.SECONDS);
    }

    private static void onClosed(WebSocket ws) {
        synchronized (JamgramRealtime.class) {
            if (socket == ws) {
                socket = null;
            }
        }
        if (JamgramSession.isLoggedIn()) {
            setState(disconnectedState());
            scheduleReconnect();
        }
    }

    private static final class Listener extends WebSocketListener {
        @Override
        public void onOpen(WebSocket webSocket, Response response) {
            attempt = 0;
            setState(ConnectionsManager.ConnectionStateConnected);
        }

        @Override
        public void onMessage(WebSocket webSocket, String text) {
            try {
                JsonObject ev = JsonParser.parseString(text).getAsJsonObject();
                long selfId = JamgramSession.userId();
                if ("hello".equals(ev.get("type").getAsString())) {
                    int serverPts = ev.get("pts").getAsInt();
                    Utilities.stageQueue.postRunnable(() -> {
                        AccountInstance instance = AccountInstance.getInstance(account);
                        if (serverPts > instance.getMessagesStorage().getLastPtsValue()) {
                            instance.getMessagesController().getDifference();
                        }
                    });
                    return;
                }
                TLRPC.TL_updates updates = TlConverter.pushUpdates(ev, selfId);
                if (updates != null) {
                    Utilities.stageQueue.postRunnable(() ->
                            AccountInstance.getInstance(account).getMessagesController().processUpdates(updates, false));
                }
            } catch (RuntimeException e) {
                Log.e(TAG, "bad push: " + text, e);
            }
        }

        @Override
        public void onClosed(WebSocket webSocket, int code, String reason) {
            JamgramRealtime.onClosed(webSocket);
        }

        @Override
        public void onFailure(WebSocket webSocket, Throwable t, Response response) {
            Log.w(TAG, "websocket failure: " + t);
            JamgramRealtime.onClosed(webSocket);
        }
    }
}
