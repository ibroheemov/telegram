package org.telegram.jamgram;

import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.media.MediaMetadataRetriever;

import com.google.gson.Gson;
import com.google.gson.GsonBuilder;
import com.google.gson.JsonArray;
import com.google.gson.JsonObject;

import org.telegram.messenger.ApplicationLoader;
import org.telegram.messenger.FileLog;
import org.telegram.messenger.MessagesController;
import org.telegram.messenger.MessagesStorage;
import org.telegram.tgnet.TLRPC;

import java.io.File;
import java.io.FileInputStream;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.io.OutputStreamWriter;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.Collections;
import java.util.Comparator;
import java.util.HashMap;
import java.util.HashSet;
import java.util.List;
import java.util.Map;

/**
 * Mock chats: conversations built on this device for screenshots, demos and mockups. They live only in local files,
 * are never sent to the server, and are answered by the shim as if they were ordinary private chats.
 *
 * Mock people get user ids from {@link #USER_BASE}, mock messages ids from {@link #MESSAGE_BASE} and mock files ids
 * from {@link #MEDIA_BASE}: ranges the server never hands out, so they cannot collide with real chats in the client.
 */
public final class MockChats {

    public static final long USER_BASE = 7_000_000_000L;
    private static final long USER_RANGE = 1_000_000_000L;
    public static final int MESSAGE_BASE = 1_500_000_000;
    public static final long MEDIA_BASE = 1L << 52;

    private static final int MAX_PHOTO_SIDE = 1280;
    private static final int MAX_AVATAR_SIDE = 640;

    /** A call shown in the chat as a call entry. */
    public static final class Call {
        public boolean video;
        /** "hangup" for a call that took place, or "missed" / "busy". */
        public String reason = "hangup";
        public int duration; // seconds, for calls that took place

        Call copy() {
            Call c = new Call();
            c.video = video;
            c.reason = reason;
            c.duration = duration;
            return c;
        }
    }

    public static final class Message {
        public int id;
        public boolean out;
        public String text = "";
        public int date;
        /** For your own messages: whether they show as read (two ticks). */
        public boolean read = true;
        public boolean edited;
        public boolean pinned;
        /** The file shown with the message, in the server's media shape; null for text. */
        public JsonObject media;
        /** Set for a call entry instead of text or media. */
        public Call call;
        public String myReaction;
        public String theirReaction;
        /** The id of the message this one answers, in the same chat. */
        public int replyTo;
        /** Forwarded messages: who wrote the original and when. */
        public long fwdFromId;
        public int fwdDate;

        public Message copy() {
            Message m = new Message();
            m.id = id;
            m.out = out;
            m.text = text;
            m.date = date;
            m.read = read;
            m.edited = edited;
            m.pinned = pinned;
            m.media = media == null ? null : media.deepCopy();
            m.call = call == null ? null : call.copy();
            m.myReaction = myReaction;
            m.theirReaction = theirReaction;
            m.replyTo = replyTo;
            m.fwdFromId = fwdFromId;
            m.fwdDate = fwdDate;
            return m;
        }
    }

    public static final class Chat {
        public long userId;
        public String firstName = "";
        public String lastName = "";
        public boolean online;
        /** Mock photo id of the profile picture, 0 for the initials avatar. */
        public long avatarId;
        public ArrayList<Message> messages = new ArrayList<>();

        public Chat copy() {
            Chat c = new Chat();
            c.userId = userId;
            c.firstName = firstName;
            c.lastName = lastName;
            c.online = online;
            c.avatarId = avatarId;
            for (Message m : messages) {
                c.messages.add(m.copy());
            }
            return c;
        }

        public Message top() {
            return messages.isEmpty() ? null : messages.get(messages.size() - 1);
        }

        public Message find(int id) {
            for (Message m : messages) {
                if (m.id == id) {
                    return m;
                }
            }
            return null;
        }
    }

    private static final class State {
        long nextUser = USER_BASE + 1;
        int nextMessage = MESSAGE_BASE;
        long nextMedia = MEDIA_BASE;
        ArrayList<Chat> chats = new ArrayList<>();
        /** Every stored file by mock id, in the server's media shape. */
        HashMap<Long, JsonObject> media = new HashMap<>();
    }

    private static final Gson GSON = new GsonBuilder().create();
    private static State state;
    private static long stateOwner;

    private MockChats() {
    }

    public static boolean isMockUser(long userId) {
        return userId >= USER_BASE && userId < USER_BASE + USER_RANGE;
    }

    public static boolean isMockMessage(int id) {
        return id >= MESSAGE_BASE;
    }

    public static boolean isMockMedia(long id) {
        return id >= MEDIA_BASE;
    }

    // ---- storage ----

    /** One file (and one media folder) per signed-in user, so mock chats never show up in another account. */
    private static File file() {
        return new File(ApplicationLoader.getFilesDirFixed(), "jamgram_mock_chats_" + JamgramSession.userId() + ".json");
    }

    private static File mediaDir() {
        File dir = new File(ApplicationLoader.getFilesDirFixed(), "jamgram_mock_media_" + JamgramSession.userId());
        //noinspection ResultOfMethodCallIgnored
        dir.mkdirs();
        return dir;
    }

    public static File mediaFile(long id) {
        return new File(mediaDir(), Long.toString(id));
    }

    private static State state() {
        long owner = JamgramSession.userId();
        if (state == null || stateOwner != owner) {
            stateOwner = owner;
            state = new State();
            File f = file();
            if (f.exists()) {
                try (InputStreamReader r = new InputStreamReader(new FileInputStream(f), StandardCharsets.UTF_8)) {
                    State loaded = GSON.fromJson(r, State.class);
                    if (loaded != null && loaded.chats != null) {
                        state = loaded;
                        if (state.media == null) {
                            state.media = new HashMap<>();
                        }
                        if (state.nextMedia < MEDIA_BASE) {
                            state.nextMedia = MEDIA_BASE;
                        }
                    }
                } catch (Exception e) {
                    FileLog.e(e);
                }
            }
        }
        return state;
    }

    private static void persist() {
        File f = file();
        File tmp = new File(f.getPath() + ".tmp");
        try (OutputStreamWriter w = new OutputStreamWriter(new FileOutputStream(tmp), StandardCharsets.UTF_8)) {
            GSON.toJson(state, w);
        } catch (Exception e) {
            FileLog.e(e);
            return;
        }
        if (!tmp.renameTo(f)) {
            FileLog.e("could not save mock chats");
        }
    }

    // ---- queries and edits (all copies, so callers never touch the stored state) ----

    public static synchronized List<Chat> all() {
        ArrayList<Chat> out = new ArrayList<>();
        for (Chat c : state().chats) {
            out.add(c.copy());
        }
        return out;
    }

    public static synchronized Chat get(long userId) {
        Chat c = find(userId);
        return c == null ? null : c.copy();
    }

    private static Chat find(long userId) {
        for (Chat c : state().chats) {
            if (c.userId == userId) {
                return c;
            }
        }
        return null;
    }

    /** The chat that holds a mock message. */
    private static Chat chatOf(int messageId) {
        for (Chat c : state().chats) {
            if (c.find(messageId) != null) {
                return c;
            }
        }
        return null;
    }

    public static synchronized Chat chatWithMessage(int messageId) {
        Chat c = chatOf(messageId);
        return c == null ? null : c.copy();
    }

    /**
     * Saves a chat built in the editor (a new one when userId is 0) and returns it as stored. Messages are kept in date
     * order and get fresh ids, since the client orders a chat by message id; replies follow their messages.
     */
    public static synchronized Chat save(Chat edited) {
        State s = state();
        Chat stored = edited.userId == 0 ? null : find(edited.userId);
        if (stored == null) {
            stored = new Chat();
            stored.userId = edited.userId != 0 ? edited.userId : s.nextUser++;
            s.chats.add(stored);
        }
        stored.firstName = edited.firstName == null ? "" : edited.firstName.trim();
        stored.lastName = edited.lastName == null ? "" : edited.lastName.trim();
        stored.online = edited.online;
        if (stored.avatarId != 0 && stored.avatarId != edited.avatarId) {
            forgetMedia(stored.avatarId);
        }
        stored.avatarId = edited.avatarId;
        ArrayList<Message> msgs = new ArrayList<>();
        for (Message m : edited.messages) {
            msgs.add(m.copy());
        }
        Collections.sort(msgs, Comparator.comparingInt(m -> m.date));
        Map<Integer, Integer> renumbered = new HashMap<>();
        for (Message m : msgs) {
            int fresh = s.nextMessage++;
            if (m.id != 0) {
                renumbered.put(m.id, fresh);
            }
            m.id = fresh;
        }
        for (Message m : msgs) {
            Integer target = renumbered.get(m.replyTo);
            m.replyTo = target == null ? 0 : target;
        }
        // Files no message uses any more go with the old version.
        for (Message old : stored.messages) {
            long id = mediaId(old);
            if (id != 0 && !usesMedia(msgs, id)) {
                forgetMedia(id);
            }
        }
        stored.messages = msgs;
        persist();
        return stored.copy();
    }

    private static long mediaId(Message m) {
        return m.media != null && m.media.has("id") ? m.media.get("id").getAsLong() : 0;
    }

    private static boolean usesMedia(List<Message> msgs, long id) {
        for (Message m : msgs) {
            if (mediaId(m) == id) {
                return true;
            }
        }
        return false;
    }

    public static synchronized void delete(long userId) {
        Chat c = find(userId);
        if (c != null) {
            for (Message m : c.messages) {
                forgetMedia(mediaId(m));
            }
            forgetMedia(c.avatarId);
            state().chats.remove(c);
            persist();
        }
    }

    /** A message sent in the chat itself: yours, sent now. */
    public static synchronized Message addOutgoing(long userId, String text, JsonObject media, int replyTo) {
        Chat c = find(userId);
        if (c == null) {
            return null;
        }
        Message m = new Message();
        m.id = state().nextMessage++;
        m.out = true;
        m.text = text == null ? "" : text;
        m.media = media;
        m.read = false;
        m.replyTo = replyTo > 0 && c.find(replyTo) != null ? replyTo : 0;
        Message top = c.top();
        m.date = Math.max((int) (System.currentTimeMillis() / 1000), top == null ? 0 : top.date);
        c.messages.add(m);
        persist();
        return m.copy();
    }

    /** A forwarded copy added to a mock chat. */
    public static synchronized Message addForwarded(long userId, Message source, long authorId, int authorDate) {
        Chat c = find(userId);
        if (c == null) {
            return null;
        }
        Message m = new Message();
        m.id = state().nextMessage++;
        m.out = true;
        m.read = false;
        m.text = source.text;
        m.media = source.media == null ? null : source.media.deepCopy();
        m.fwdFromId = authorId;
        m.fwdDate = authorDate;
        Message top = c.top();
        m.date = Math.max((int) (System.currentTimeMillis() / 1000), top == null ? 0 : top.date);
        c.messages.add(m);
        persist();
        return m.copy();
    }

    /** Applies a change to one stored message and returns the result, or null if it is gone. */
    public interface MessageChange {
        void apply(Message m);
    }

    public static synchronized Message change(int messageId, MessageChange change) {
        Chat c = chatOf(messageId);
        if (c == null) {
            return null;
        }
        Message m = c.find(messageId);
        change.apply(m);
        persist();
        return m.copy();
    }

    /** Unpins every message in a chat and returns their ids. */
    public static synchronized ArrayList<Integer> unpinAll(long userId) {
        ArrayList<Integer> ids = new ArrayList<>();
        Chat c = find(userId);
        if (c != null) {
            for (Message m : c.messages) {
                if (m.pinned) {
                    m.pinned = false;
                    ids.add(m.id);
                }
            }
            persist();
        }
        return ids;
    }

    /** Removes messages from whichever mock chat holds them; returns how many went. */
    public static synchronized int deleteMessages(List<Integer> ids) {
        int removed = 0;
        for (Chat c : state().chats) {
            for (int i = c.messages.size() - 1; i >= 0; i--) {
                Message m = c.messages.get(i);
                if (ids.contains(m.id)) {
                    c.messages.remove(i);
                    if (!usesMedia(c.messages, mediaId(m))) {
                        forgetMedia(mediaId(m));
                    }
                    removed++;
                }
            }
        }
        if (removed > 0) {
            persist();
        }
        return removed;
    }

    public static synchronized void clearHistory(long userId) {
        Chat c = find(userId);
        if (c != null) {
            for (Message m : c.messages) {
                forgetMedia(mediaId(m));
            }
            c.messages.clear();
            persist();
        }
    }

    // ---- files ----

    public static synchronized JsonObject mediaInfo(long id) {
        JsonObject info = state().media.get(id);
        return info == null ? null : info.deepCopy();
    }

    private static void forgetMedia(long id) {
        if (id == 0 || !isMockMedia(id)) {
            return; // files of real messages forwarded in belong to the server
        }
        JsonObject info = state().media.remove(id);
        //noinspection ResultOfMethodCallIgnored
        mediaFile(id).delete();
        if (info != null && info.has("thumb_id")) {
            forgetMedia(info.get("thumb_id").getAsLong());
        }
    }

    /** Removes files stored for a draft that the saved chats do not use (the editor was closed without saving). */
    public static synchronized void discardUnused(java.util.Collection<Long> ids) {
        HashSet<Long> used = new HashSet<>();
        for (Chat c : state().chats) {
            used.add(c.avatarId);
            for (Message m : c.messages) {
                long id = mediaId(m);
                used.add(id);
                JsonObject info = id == 0 ? null : state().media.get(id);
                if (info != null && info.has("thumb_id")) {
                    used.add(info.get("thumb_id").getAsLong());
                }
            }
        }
        boolean changed = false;
        for (long id : ids) {
            if (!used.contains(id) && state().media.containsKey(id)) {
                forgetMedia(id);
                changed = true;
            }
        }
        if (changed) {
            persist();
        }
    }

    private static synchronized long newMediaId() {
        return state().nextMedia++;
    }

    private static synchronized JsonObject register(long id, JsonObject info) {
        info.addProperty("id", id);
        state().media.put(id, info);
        persist();
        return info.deepCopy();
    }

    /** Copies a stream into a new mock file and returns its id. */
    private static long copyIn(InputStream in) throws java.io.IOException {
        long id = newMediaId();
        try (OutputStream out = new FileOutputStream(mediaFile(id))) {
            byte[] buf = new byte[64 * 1024];
            int n;
            while ((n = in.read(buf)) > 0) {
                out.write(buf, 0, n);
            }
        }
        return id;
    }

    /** Stores a photo, scaled down to at most maxSide and saved as JPEG like the client does for chats. */
    private static JsonObject storePhoto(File source, int maxSide) throws java.io.IOException {
        BitmapFactory.Options bounds = new BitmapFactory.Options();
        bounds.inJustDecodeBounds = true;
        BitmapFactory.decodeFile(source.getPath(), bounds);
        if (bounds.outWidth <= 0 || bounds.outHeight <= 0) {
            throw new java.io.IOException("not an image");
        }
        BitmapFactory.Options opts = new BitmapFactory.Options();
        opts.inSampleSize = 1;
        while (Math.max(bounds.outWidth, bounds.outHeight) / (opts.inSampleSize * 2) >= maxSide) {
            opts.inSampleSize *= 2;
        }
        Bitmap bitmap = BitmapFactory.decodeFile(source.getPath(), opts);
        if (bitmap == null) {
            throw new java.io.IOException("not an image");
        }
        float scale = Math.min(1f, maxSide / (float) Math.max(bitmap.getWidth(), bitmap.getHeight()));
        if (scale < 1f) {
            Bitmap scaled = Bitmap.createScaledBitmap(bitmap, Math.round(bitmap.getWidth() * scale), Math.round(bitmap.getHeight() * scale), true);
            bitmap.recycle();
            bitmap = scaled;
        }
        return storeBitmap(bitmap);
    }

    private static JsonObject storeBitmap(Bitmap bitmap) throws java.io.IOException {
        long id = newMediaId();
        File f = mediaFile(id);
        try (OutputStream out = new FileOutputStream(f)) {
            bitmap.compress(Bitmap.CompressFormat.JPEG, 87, out);
        }
        JsonObject info = new JsonObject();
        info.addProperty("type", "photo");
        info.addProperty("width", bitmap.getWidth());
        info.addProperty("height", bitmap.getHeight());
        info.addProperty("size", f.length());
        bitmap.recycle();
        return register(id, info);
    }

    /**
     * Stores a file for a mock message. mime and name come from the sender; images become photos, videos get their
     * size, length and a preview frame, audio its length, title and artist.
     */
    public static JsonObject storeFile(File source, String mime, String name, boolean asFile) throws java.io.IOException {
        mime = mime == null ? "application/octet-stream" : mime;
        if (!asFile && (mime.equals("image/jpeg") || mime.equals("image/png") || mime.equals("image/webp") || mime.equals("image/heic"))) {
            return storePhoto(source, MAX_PHOTO_SIDE);
        }
        long id;
        try (InputStream in = new FileInputStream(source)) {
            id = copyIn(in);
        }
        File f = mediaFile(id);
        JsonObject info = new JsonObject();
        info.addProperty("size", f.length());
        info.addProperty("mime", mime);
        info.addProperty("name", name == null ? f.getName() : name);
        boolean video = !asFile && mime.startsWith("video/");
        boolean audio = !asFile && mime.startsWith("audio/");
        info.addProperty("type", video ? "video" : audio ? "audio" : "document");
        if (video || audio) {
            MediaMetadataRetriever r = new MediaMetadataRetriever();
            try {
                r.setDataSource(f.getPath());
                String ms = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION);
                info.addProperty("duration", ms == null ? 0 : (int) Math.round(Long.parseLong(ms) / 1000.0));
                if (video) {
                    String w = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH);
                    String h = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT);
                    String rot = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_ROTATION);
                    boolean turned = rot != null && (rot.equals("90") || rot.equals("270"));
                    info.addProperty("width", w == null ? 0 : Integer.parseInt(turned ? h : w));
                    info.addProperty("height", h == null ? 0 : Integer.parseInt(turned ? w : h));
                    Bitmap frame = r.getFrameAtTime(0);
                    if (frame != null) {
                        float scale = Math.min(1f, 320f / Math.max(frame.getWidth(), frame.getHeight()));
                        Bitmap small = Bitmap.createScaledBitmap(frame, Math.max(1, Math.round(frame.getWidth() * scale)), Math.max(1, Math.round(frame.getHeight() * scale)), true);
                        if (small != frame) {
                            frame.recycle();
                        }
                        info.addProperty("thumb_id", storeBitmap(small).get("id").getAsLong());
                    }
                } else {
                    String title = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_TITLE);
                    String artist = r.extractMetadata(MediaMetadataRetriever.METADATA_KEY_ARTIST);
                    if (title != null) {
                        info.addProperty("title", title);
                    }
                    if (artist != null) {
                        info.addProperty("performer", artist);
                    }
                }
            } catch (Exception e) {
                FileLog.e(e); // the file still sends, without the details
            } finally {
                try {
                    r.release();
                } catch (Exception ignored) {
                }
            }
        }
        return register(id, info);
    }

    /** Stores a profile picture for a mock person and returns its photo id. */
    public static long storeAvatar(File source) throws java.io.IOException {
        return storePhoto(source, MAX_AVATAR_SIDE).get("id").getAsLong();
    }

    /** The details the client sent with an upload (voice notes, round videos, music tags), applied to a stored file. */
    public static synchronized JsonObject annotate(long id, JsonObject extra) {
        JsonObject info = state().media.get(id);
        if (info == null) {
            return null;
        }
        for (Map.Entry<String, com.google.gson.JsonElement> e : extra.entrySet()) {
            info.add(e.getKey(), e.getValue());
        }
        persist();
        return info.deepCopy();
    }

    // ---- the chats in the server's JSON shape, so TlConverter turns them into client objects ----

    public static JsonObject userJson(Chat c) {
        JsonObject u = new JsonObject();
        u.addProperty("id", c.userId);
        u.addProperty("first_name", c.firstName);
        u.addProperty("last_name", c.lastName);
        u.addProperty("username", "");
        u.addProperty("online", c.online);
        if (c.avatarId != 0) {
            u.addProperty("avatar_id", c.avatarId);
        }
        Message lastTheirs = null;
        for (Message m : c.messages) {
            if (!m.out) {
                lastTheirs = m;
            }
        }
        u.addProperty("last_seen", lastTheirs != null ? lastTheirs.date : 0);
        return u;
    }

    public static JsonObject messageJson(Chat c, Message m, long selfId) {
        JsonObject j = new JsonObject();
        j.addProperty("id", m.id);
        JsonObject peer = new JsonObject();
        peer.addProperty("type", "user");
        peer.addProperty("id", c.userId);
        j.add("peer", peer);
        j.addProperty("from_id", m.out ? selfId : c.userId);
        j.addProperty("out", m.out);
        j.addProperty("text", m.call != null ? "" : m.text);
        j.addProperty("date", m.date);
        if (m.call != null) {
            JsonObject svc = new JsonObject();
            svc.addProperty("type", "phone_call");
            svc.addProperty("reason", m.call.reason);
            svc.addProperty("duration", "hangup".equals(m.call.reason) ? m.call.duration : 0);
            svc.addProperty("video", m.call.video);
            j.add("service", svc);
            return j;
        }
        if (m.edited) {
            j.addProperty("edited_at", m.date);
        }
        if (m.media != null) {
            j.add("media", m.media.deepCopy());
        }
        if (m.pinned) {
            j.addProperty("pinned", true);
        }
        if (m.replyTo != 0) {
            j.addProperty("reply_to", m.replyTo);
        }
        if (m.fwdDate != 0) {
            JsonObject fwd = new JsonObject();
            fwd.addProperty("from_id", m.fwdFromId);
            fwd.addProperty("date", m.fwdDate);
            j.add("fwd_from", fwd);
        }
        JsonArray reactions = new JsonArray();
        addReaction(reactions, m.myReaction, true);
        addReaction(reactions, m.theirReaction, false);
        if (reactions.size() > 0) {
            j.add("reactions", reactions);
        }
        return j;
    }

    private static void addReaction(JsonArray list, String emoji, boolean mine) {
        if (emoji == null || emoji.isEmpty()) {
            return;
        }
        for (int i = 0; i < list.size(); i++) {
            JsonObject r = list.get(i).getAsJsonObject();
            if (emoji.equals(r.get("emoji").getAsString())) {
                r.addProperty("count", r.get("count").getAsInt() + 1);
                if (mine) {
                    r.addProperty("chosen", true);
                }
                return;
            }
        }
        JsonObject r = new JsonObject();
        r.addProperty("emoji", emoji);
        r.addProperty("count", 1);
        r.addProperty("chosen", mine);
        list.add(r);
    }

    public static TLRPC.User user(Chat c, long selfId) {
        return TlConverter.user(userJson(c), selfId);
    }

    public static TLRPC.Message message(Chat c, Message m, long selfId) {
        return TlConverter.message(messageJson(c, m, selfId), selfId, false);
    }

    /** The chat-list entry: everything they wrote counts as read; yours show read up to the last one marked read. */
    public static TLRPC.TL_dialog dialog(Chat c) {
        TLRPC.TL_dialog d = new TLRPC.TL_dialog();
        TLRPC.TL_peerUser peer = new TLRPC.TL_peerUser();
        peer.user_id = c.userId;
        d.peer = peer;
        Message top = c.top();
        d.top_message = top == null ? 0 : top.id;
        d.last_message_date = top == null ? 0 : top.date;
        d.read_inbox_max_id = d.top_message;
        for (Message m : c.messages) {
            if (m.out && m.read) {
                d.read_outbox_max_id = m.id;
            }
        }
        d.notify_settings = new TLRPC.TL_peerNotifySettings();
        return d;
    }

    /** All mock chats that have messages, as a dialogs page. */
    public static synchronized TLRPC.TL_messages_dialogs dialogs(long selfId) {
        TLRPC.TL_messages_dialogs out = new TLRPC.TL_messages_dialogs();
        for (Chat c : state().chats) {
            Message top = c.top();
            if (top == null) {
                continue;
            }
            out.dialogs.add(dialog(c));
            out.messages.add(message(c, top, selfId));
            out.users.add(user(c, selfId));
        }
        out.count = out.dialogs.size();
        return out;
    }

    /** Shows the stored version of a chat: the client drops its cached copy and reloads it from the shim. */
    public static void applyToClient(int account, long userId) {
        Chat c = get(userId);
        MessagesController mc = MessagesController.getInstance(account);
        MessagesStorage storage = MessagesStorage.getInstance(account);
        storage.deleteDialog(userId, 1);
        if (c == null) {
            return;
        }
        long selfId = JamgramSession.userId();
        TLRPC.User user = user(c, selfId);
        ArrayList<TLRPC.User> users = new ArrayList<>();
        users.add(user);
        mc.putUser(user, false, true);
        storage.putUsersAndChats(users, null, true, true);
        if (c.top() == null) {
            return;
        }
        TLRPC.TL_messages_dialogs page = new TLRPC.TL_messages_dialogs();
        page.dialogs.add(dialog(c));
        page.messages.add(message(c, c.top(), selfId));
        page.users.add(user);
        page.count = 1;
        mc.processDialogsUpdate(page, null, false);
    }
}
