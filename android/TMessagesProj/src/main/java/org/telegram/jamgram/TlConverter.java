package org.telegram.jamgram;

import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;

import org.telegram.tgnet.TLRPC;
import org.telegram.tgnet.tl.TL_phone;
import org.telegram.tgnet.tl.TL_update;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.Set;

/** Converts Jamgram server JSON into the TLRPC objects the Telegram UI consumes. */
public final class TlConverter {

    private static final int FLAG_MESSAGE_OUT = 1 << 1;
    private static final int FLAG_MESSAGE_FROM_ID = TLRPC.MESSAGE_FLAG_HAS_FROM_ID;
    private static final int FLAG_MESSAGE_EDIT_DATE = 1 << 15;

    private TlConverter() {
    }

    public static TLRPC.Peer peerUser(long id) {
        TLRPC.TL_peerUser peer = new TLRPC.TL_peerUser();
        peer.user_id = id;
        return peer;
    }

    public static TLRPC.Peer peerChat(long id) {
        TLRPC.TL_peerChat peer = new TLRPC.TL_peerChat();
        peer.chat_id = id;
        return peer;
    }

    /** Converts {"type": "user"|"chat", "id": n}. */
    public static TLRPC.Peer peer(JsonObject j) {
        long id = lng(j, "id");
        return "chat".equals(str(j, "type")) ? peerChat(id) : peerUser(id);
    }

    private static long lng(JsonObject o, String key) {
        return o.has(key) && !o.get(key).isJsonNull() ? o.get(key).getAsLong() : 0;
    }

    private static int num(JsonObject o, String key) {
        return o.has(key) && !o.get(key).isJsonNull() ? o.get(key).getAsInt() : 0;
    }

    private static String str(JsonObject o, String key) {
        return o.has(key) && !o.get(key).isJsonNull() ? o.get(key).getAsString() : "";
    }

    private static boolean has(JsonObject o, String key) {
        return o.has(key) && !o.get(key).isJsonNull();
    }

    public static TLRPC.User user(JsonObject j, long selfId) {
        TLRPC.TL_user user = new TLRPC.TL_user();
        user.id = lng(j, "id");
        user.first_name = str(j, "first_name");
        user.last_name = str(j, "last_name");
        String username = str(j, "username");
        user.username = username.isEmpty() ? null : username;
        // The client builds avatar locations only for users with an access hash; the server never checks it.
        user.access_hash = 1;
        user.flags = 1 | 2 | 4 | (user.username != null ? 8 : 0);
        user.self = user.id == selfId;
        TLRPC.UserStatus status = status(has(j, "online") && j.get("online").getAsBoolean(), lng(j, "last_seen"));
        if (status != null) {
            user.status = status;
            user.flags |= 64;
        }
        long avatar = lng(j, "avatar_id");
        if (avatar != 0) {
            TLRPC.TL_userProfilePhoto photo = new TLRPC.TL_userProfilePhoto();
            photo.photo_id = avatar;
            photo.dc_id = 1;
            photo.photo_small = fileLocation(avatar, 'a');
            photo.photo_big = fileLocation(avatar, 'c');
            user.photo = photo;
            user.flags |= 32;
        }
        return user;
    }

    /** An online status never expires on its own; the server sends an explicit offline event. */
    private static TLRPC.UserStatus status(boolean online, long lastSeen) {
        if (online) {
            TLRPC.TL_userStatusOnline s = new TLRPC.TL_userStatusOnline();
            s.expires = (int) (System.currentTimeMillis() / 1000) + 24 * 3600;
            return s;
        }
        if (lastSeen > 0) {
            TLRPC.TL_userStatusOffline s = new TLRPC.TL_userStatusOffline();
            s.expires = (int) lastSeen;
            return s;
        }
        return null;
    }

    public static ArrayList<TLRPC.User> users(JsonArray arr, long selfId) {
        ArrayList<TLRPC.User> out = new ArrayList<>();
        if (arr != null) {
            for (JsonElement e : arr) {
                out.add(user(e.getAsJsonObject(), selfId));
            }
        }
        return out;
    }

    public static TLRPC.Chat chat(JsonObject j, long selfId) {
        TLRPC.TL_chat chat = new TLRPC.TL_chat();
        chat.id = lng(j, "id");
        chat.title = str(j, "title");
        chat.date = num(j, "date");
        chat.participants_count = num(j, "participants_count");
        chat.version = num(j, "version");
        chat.creator = lng(j, "creator_id") == selfId;
        chat.left = has(j, "left") && j.get("left").getAsBoolean();
        long avatar = lng(j, "avatar_id");
        if (avatar != 0) {
            TLRPC.TL_chatPhoto photo = new TLRPC.TL_chatPhoto();
            photo.photo_id = avatar;
            photo.dc_id = 1;
            photo.photo_small = fileLocation(avatar, 'a');
            photo.photo_big = fileLocation(avatar, 'c');
            chat.photo = photo;
        } else {
            chat.photo = new TLRPC.TL_chatPhotoEmpty();
        }
        // Without explicit "nothing banned" rights the client treats every member as restricted.
        chat.default_banned_rights = new TLRPC.TL_chatBannedRights();
        chat.flags |= 1 << 18;
        return chat;
    }

    public static ArrayList<TLRPC.Chat> chats(JsonArray arr, long selfId) {
        ArrayList<TLRPC.Chat> out = new ArrayList<>();
        if (arr != null) {
            for (JsonElement e : arr) {
                out.add(chat(e.getAsJsonObject(), selfId));
            }
        }
        return out;
    }

    private static ArrayList<Long> longs(JsonArray arr) {
        ArrayList<Long> out = new ArrayList<>();
        if (arr != null) {
            for (JsonElement e : arr) {
                out.add(e.getAsLong());
            }
        }
        return out;
    }

    private static TLRPC.MessageAction action(JsonObject s) {
        switch (str(s, "type")) {
            case "chat_create": {
                TLRPC.TL_messageActionChatCreate a = new TLRPC.TL_messageActionChatCreate();
                a.title = str(s, "title");
                a.users = longs(s.has("user_ids") ? s.getAsJsonArray("user_ids") : null);
                return a;
            }
            case "chat_add_user": {
                TLRPC.TL_messageActionChatAddUser a = new TLRPC.TL_messageActionChatAddUser();
                a.users = longs(s.has("user_ids") ? s.getAsJsonArray("user_ids") : null);
                return a;
            }
            case "chat_delete_user": {
                TLRPC.TL_messageActionChatDeleteUser a = new TLRPC.TL_messageActionChatDeleteUser();
                a.user_id = lng(s, "user_id");
                return a;
            }
            case "chat_edit_title": {
                TLRPC.TL_messageActionChatEditTitle a = new TLRPC.TL_messageActionChatEditTitle();
                a.title = str(s, "title");
                return a;
            }
            case "chat_edit_photo": {
                long photoId = lng(s, "photo_id");
                if (photoId == 0) {
                    return new TLRPC.TL_messageActionChatDeletePhoto();
                }
                TLRPC.TL_messageActionChatEditPhoto a = new TLRPC.TL_messageActionChatEditPhoto();
                a.photo = photoMedia(photoId, 640, 640, 0, 0).photo;
                return a;
            }
            case "pin_message":
                return new TLRPC.TL_messageActionPinMessage();
            case "phone_call": {
                TLRPC.TL_messageActionPhoneCall a = new TLRPC.TL_messageActionPhoneCall();
                a.video = s.has("video") && s.get("video").getAsBoolean();
                a.reason = discardReason(str(s, "reason"));
                a.flags |= 1;
                if (num(s, "duration") > 0) {
                    a.duration = num(s, "duration");
                    a.flags |= 2;
                }
                return a;
            }
            default:
                return new TLRPC.TL_messageActionEmpty();
        }
    }

    public static TLRPC.PhoneCallDiscardReason discardReason(String reason) {
        switch (reason) {
            case "missed":
                return new TLRPC.TL_phoneCallDiscardReasonMissed();
            case "busy":
                return new TLRPC.TL_phoneCallDiscardReasonBusy();
            case "disconnect":
                return new TLRPC.TL_phoneCallDiscardReasonDisconnect();
            default:
                return new TLRPC.TL_phoneCallDiscardReasonHangup();
        }
    }

    private static byte[] bytes(JsonObject o, String key) {
        return has(o, key) ? android.util.Base64.decode(o.get(key).getAsString(), android.util.Base64.DEFAULT) : new byte[0];
    }

    private static TL_phone.TL_phoneCallProtocol protocol(JsonObject o) {
        TL_phone.TL_phoneCallProtocol p = new TL_phone.TL_phoneCallProtocol();
        JsonObject j = has(o, "protocol") && o.get("protocol").isJsonObject() ? o.getAsJsonObject("protocol") : new JsonObject();
        p.udp_p2p = j.has("udp_p2p") && j.get("udp_p2p").getAsBoolean();
        p.udp_reflector = j.has("udp_reflector") && j.get("udp_reflector").getAsBoolean();
        p.min_layer = num(j, "min_layer");
        p.max_layer = num(j, "max_layer");
        if (j.has("library_versions")) {
            for (JsonElement e : j.getAsJsonArray("library_versions")) {
                p.library_versions.add(e.getAsString());
            }
        }
        return p;
    }

    /** One call as the given viewer's client models it at the call's current state. */
    public static TL_phone.PhoneCall phoneCall(JsonObject c, long selfId) {
        long callerId = lng(c, "caller_id");
        long calleeId = lng(c, "callee_id");
        boolean iAmCaller = selfId == callerId;
        boolean video = c.has("video") && c.get("video").getAsBoolean();
        TL_phone.PhoneCall out;
        switch (str(c, "state")) {
            case "requested":
                if (iAmCaller) {
                    TL_phone.TL_phoneCallWaiting waiting = new TL_phone.TL_phoneCallWaiting();
                    if (num(c, "receive_date") > 0) {
                        waiting.receive_date = num(c, "receive_date");
                        waiting.flags |= 1;
                    }
                    out = waiting;
                } else {
                    TL_phone.phoneCallRequested requested = new TL_phone.phoneCallRequested();
                    requested.g_a_hash = bytes(c, "g_a_hash");
                    out = requested;
                }
                break;
            case "accepted":
                if (iAmCaller) {
                    TL_phone.TL_phoneCallAccepted accepted = new TL_phone.TL_phoneCallAccepted();
                    accepted.g_b = bytes(c, "g_b");
                    out = accepted;
                } else {
                    out = new TL_phone.TL_phoneCallWaiting();
                }
                break;
            case "confirmed": {
                TL_phone.TL_phoneCall call = new TL_phone.TL_phoneCall();
                call.g_a_or_b = iAmCaller ? bytes(c, "g_b") : bytes(c, "g_a");
                call.key_fingerprint = lng(c, "key_fingerprint");
                call.start_date = num(c, "start_date");
                TL_phone.TL_phoneCallProtocol proto = protocol(c);
                call.p2p_allowed = proto.udp_p2p;
                if (has(c, "connections")) {
                    for (JsonElement e : c.getAsJsonArray("connections")) {
                        JsonObject k = e.getAsJsonObject();
                        TLRPC.TL_phoneConnectionWebrtc conn = new TLRPC.TL_phoneConnectionWebrtc();
                        conn.id = lng(k, "id");
                        conn.ip = str(k, "host");
                        conn.ipv6 = "";
                        conn.port = num(k, "port");
                        conn.username = str(k, "username");
                        conn.password = str(k, "password");
                        conn.turn = k.get("turn").getAsBoolean();
                        conn.stun = k.get("stun").getAsBoolean();
                        call.connections.add(conn);
                    }
                }
                out = call;
                break;
            }
            default: {
                TL_phone.TL_phoneCallDiscarded discarded = new TL_phone.TL_phoneCallDiscarded();
                discarded.reason = discardReason(str(c, "reason"));
                discarded.flags |= 1;
                if (num(c, "duration") > 0) {
                    discarded.duration = num(c, "duration");
                    discarded.flags |= 2;
                }
                out = discarded;
            }
        }
        out.id = lng(c, "id");
        out.access_hash = 1;
        out.date = num(c, "date");
        out.admin_id = callerId;
        out.participant_id = calleeId;
        out.video = video;
        if (out.protocol == null) {
            out.protocol = protocol(c);
        }
        return out;
    }

    /** The client derives an avatar's cache key from this; it never names a real location on any server. */
    private static TLRPC.FileLocation fileLocation(long photoId, char kind) {
        TLRPC.TL_fileLocationToBeDeprecated location = new TLRPC.TL_fileLocationToBeDeprecated();
        location.volume_id = -photoId;
        location.local_id = kind;
        return location;
    }

    /** Photos, videos and files as the client models them; the shim serves their bytes from /v1/media/{id}. */
    public static TLRPC.MessageMedia mediaFromJson(JsonObject media, int date) {
        String type = str(media, "type");
        if (!"video".equals(type) && !"document".equals(type) && !"audio".equals(type)) {
            return photoMedia(media, date);
        }
        long id = lng(media, "id");
        TLRPC.TL_document doc = new TLRPC.TL_document();
        doc.id = id;
        doc.access_hash = 1;
        doc.file_reference = new byte[0];
        doc.date = date;
        doc.mime_type = str(media, "mime");
        doc.size = lng(media, "size");
        doc.dc_id = 1;
        String name = str(media, "name");
        if (!name.isEmpty()) {
            TLRPC.TL_documentAttributeFilename filename = new TLRPC.TL_documentAttributeFilename();
            filename.file_name = name;
            doc.attributes.add(filename);
        }
        int w = num(media, "width");
        int h = num(media, "height");
        boolean video = "video".equals(type);
        boolean round = video && bool(media, "round");
        boolean voice = "audio".equals(type) && bool(media, "voice");
        if (video) {
            TLRPC.TL_documentAttributeVideo attr = new TLRPC.TL_documentAttributeVideo();
            attr.duration = num(media, "duration");
            attr.w = w;
            attr.h = h;
            attr.supports_streaming = true;
            attr.round_message = round;
            doc.attributes.add(attr);
        } else if ("audio".equals(type)) {
            TLRPC.TL_documentAttributeAudio attr = new TLRPC.TL_documentAttributeAudio();
            attr.duration = num(media, "duration");
            attr.voice = voice;
            if (voice && has(media, "waveform")) {
                attr.waveform = android.util.Base64.decode(str(media, "waveform"), android.util.Base64.DEFAULT);
                attr.flags |= 4;
            }
            if (has(media, "title")) {
                attr.title = str(media, "title");
                attr.flags |= 1;
            }
            if (has(media, "performer")) {
                attr.performer = str(media, "performer");
                attr.flags |= 2;
            }
            doc.attributes.add(attr);
        }
        if (lng(media, "thumb_id") != 0) {
            TLRPC.TL_photoSize thumb = new TLRPC.TL_photoSize();
            thumb.type = "m";
            int max = Math.max(w, h);
            thumb.w = max > 320 ? w * 320 / max : w;
            thumb.h = max > 320 ? h * 320 / max : h;
            thumb.location = new TLRPC.TL_fileLocationToBeDeprecated();
            thumb.location.volume_id = -id;
            thumb.location.local_id = 1000 + 'm';
            doc.thumbs.add(thumb);
            doc.flags |= 1;
        }
        TLRPC.TL_messageMediaDocument out = new TLRPC.TL_messageMediaDocument();
        out.flags = 1;
        out.video = video && !round;
        out.round = round;
        out.voice = voice;
        out.document = doc;
        return out;
    }

    private static boolean bool(JsonObject o, String key) {
        return has(o, key) && o.get(key).getAsBoolean();
    }

    /** A link preview as the client shows it under a message or above the input field. */
    public static TLRPC.TL_messageMediaWebPage webPageMedia(JsonObject w, int date) {
        TLRPC.TL_webPage page = new TLRPC.TL_webPage();
        page.url = str(w, "url");
        page.display_url = page.url.replaceFirst("^https?://", "");
        page.id = page.url.hashCode() & 0xffffffffL | 1L << 40; // stable per URL, never 0
        page.type = "article";
        page.flags |= 1;
        if (has(w, "site_name")) {
            page.site_name = str(w, "site_name");
            page.flags |= 2;
        }
        if (has(w, "title")) {
            page.title = str(w, "title");
            page.flags |= 4;
        }
        if (has(w, "description")) {
            page.description = str(w, "description");
            page.flags |= 8;
        }
        if (lng(w, "photo_id") != 0) {
            page.photo = photoMedia(lng(w, "photo_id"), num(w, "photo_w"), num(w, "photo_h"), 0, date).photo;
            page.flags |= 16;
        }
        TLRPC.TL_messageMediaWebPage media = new TLRPC.TL_messageMediaWebPage();
        media.webpage = page;
        return media;
    }

    /** The reaction chips of a message as one viewer sees them, or null when there are none. */
    public static TLRPC.TL_messageReactions messageReactions(JsonObject j) {
        if (!has(j, "reactions")) {
            return null;
        }
        TLRPC.TL_messageReactions reactions = new TLRPC.TL_messageReactions();
        for (JsonElement e : j.getAsJsonArray("reactions")) {
            JsonObject r = e.getAsJsonObject();
            TLRPC.TL_reactionEmoji emoji = new TLRPC.TL_reactionEmoji();
            emoji.emoticon = str(r, "emoji");
            TLRPC.TL_reactionCount count = new TLRPC.TL_reactionCount();
            count.reaction = emoji;
            count.count = num(r, "count");
            if (r.get("chosen").getAsBoolean()) {
                count.flags |= 1;
                count.chosen = true;
                count.chosen_order = 1;
            }
            reactions.results.add(count);
        }
        return reactions;
    }

    /**
     * A reaction change. The client applies updateMessageReactions without touching pts, but the server counts
     * it in the user's update sequence, so an empty delete carries the pts to keep gap detection in step.
     */
    private static java.util.List<TLRPC.Update> reactionUpdates(JsonObject ev) {
        JsonObject msg = ev.getAsJsonObject("message");
        TL_update.TL_updateDeleteMessages filler = new TL_update.TL_updateDeleteMessages();
        filler.pts = num(ev, "pts");
        filler.pts_count = 1;
        TL_update.TL_updateMessageReactions u = new TL_update.TL_updateMessageReactions();
        u.peer = peer(msg.getAsJsonObject("peer"));
        u.msg_id = num(msg, "id");
        u.reactions = messageReactions(msg);
        if (u.reactions == null) {
            u.reactions = new TLRPC.TL_messageReactions();
        }
        java.util.List<TLRPC.Update> out = new ArrayList<>();
        out.add(filler);
        out.add(u);
        return out;
    }

    /** A photo as the client models it: one JPEG size whose file the shim serves from /v1/media/{id}. */
    public static TLRPC.TL_messageMediaPhoto photoMedia(JsonObject media, int date) {
        return photoMedia(lng(media, "id"), num(media, "width"), num(media, "height"), num(media, "size"), date);
    }

    public static TLRPC.TL_messageMediaPhoto photoMedia(long id, int width, int height, int size, int date) {
        TLRPC.TL_photoSize sz = new TLRPC.TL_photoSize();
        sz.type = "x";
        sz.w = width;
        sz.h = height;
        sz.size = size;
        sz.location = new TLRPC.TL_fileLocationToBeDeprecated();
        sz.location.volume_id = -id;
        sz.location.local_id = 'x';
        TLRPC.TL_photo photo = new TLRPC.TL_photo();
        photo.id = id;
        photo.file_reference = new byte[0];
        photo.date = date;
        photo.dc_id = 1;
        photo.sizes.add(sz);
        TLRPC.TL_messageMediaPhoto out = new TLRPC.TL_messageMediaPhoto();
        out.flags = 1;
        out.photo = photo;
        return out;
    }

    /** markUnread is set for messages delivered as new (push or difference), never for history pages. */
    public static TLRPC.Message message(JsonObject j, long selfId, boolean markUnread) {
        JsonObject peer = j.getAsJsonObject("peer");
        boolean group = "chat".equals(str(peer, "type"));
        long peerId = lng(peer, "id");
        boolean out = j.get("out").getAsBoolean();
        boolean service = has(j, "service");

        TLRPC.Message m;
        if (service) {
            TLRPC.TL_messageService svc = new TLRPC.TL_messageService();
            svc.action = action(j.getAsJsonObject("service"));
            m = svc;
        } else {
            TLRPC.TL_message text = new TLRPC.TL_message();
            text.message = str(j, "text");
            if (has(j, "media")) {
                text.media = mediaFromJson(j.getAsJsonObject("media"), num(j, "date"));
                text.flags |= TLRPC.MESSAGE_FLAG_HAS_MEDIA;
            } else if (has(j, "webpage")) {
                text.media = webPageMedia(j.getAsJsonObject("webpage"), num(j, "date"));
                text.flags |= TLRPC.MESSAGE_FLAG_HAS_MEDIA;
            }
            TLRPC.TL_messageReactions reactions = messageReactions(j);
            if (reactions != null) {
                text.reactions = reactions;
                text.flags |= 1 << 20;
            }
            m = text;
        }
        m.id = num(j, "id");
        m.date = num(j, "date");
        m.out = out;
        m.flags |= FLAG_MESSAGE_FROM_ID | (out ? FLAG_MESSAGE_OUT : 0);
        m.from_id = peerUser(lng(j, "from_id"));
        if (group) {
            m.peer_id = peerChat(peerId);
            m.dialog_id = -peerId;
        } else {
            m.peer_id = peerUser(out ? peerId : selfId);
            m.dialog_id = peerId;
        }
        m.unread = markUnread && !out && !service;
        if (num(j, "reply_to") > 0) {
            TLRPC.TL_messageReplyHeader reply = new TLRPC.TL_messageReplyHeader();
            reply.reply_to_msg_id = num(j, "reply_to");
            reply.flags |= 1 << 4;
            m.reply_to = reply;
            m.flags |= TLRPC.MESSAGE_FLAG_REPLY;
        }
        if (has(j, "fwd_from")) {
            JsonObject f = j.getAsJsonObject("fwd_from");
            TLRPC.TL_messageFwdHeader fwd = new TLRPC.TL_messageFwdHeader();
            fwd.date = num(f, "date");
            if (lng(f, "from_id") != 0) {
                fwd.from_id = peerUser(lng(f, "from_id"));
                fwd.flags |= 1;
            }
            m.fwd_from = fwd;
            m.flags |= TLRPC.MESSAGE_FLAG_FWD;
        }
        if (has(j, "pinned") && j.get("pinned").getAsBoolean()) {
            m.pinned = true;
            m.flags |= 1 << 24;
        }
        if (has(j, "edited_at")) {
            m.edit_date = j.get("edited_at").getAsInt();
            m.flags |= FLAG_MESSAGE_EDIT_DATE;
        }
        return m;
    }

    public static TLRPC.Dialog dialog(JsonObject j) {
        JsonObject top = j.getAsJsonObject("top_message");
        TLRPC.TL_dialog d = new TLRPC.TL_dialog();
        d.peer = peer(j.getAsJsonObject("peer"));
        d.top_message = num(top, "id");
        d.read_inbox_max_id = num(j, "read_inbox_max_id");
        d.read_outbox_max_id = num(j, "read_outbox_max_id");
        d.unread_count = num(j, "unread_count");
        d.notify_settings = new TLRPC.TL_peerNotifySettings();
        d.last_message_date = num(top, "date");
        return d;
    }

    public static TLRPC.TL_messages_dialogs dialogs(JsonObject res, long selfId) {
        TLRPC.TL_messages_dialogs out = new TLRPC.TL_messages_dialogs();
        for (JsonElement e : res.getAsJsonArray("dialogs")) {
            JsonObject d = e.getAsJsonObject();
            out.dialogs.add(dialog(d));
            out.messages.add(message(d.getAsJsonObject("top_message"), selfId, false));
        }
        out.users.addAll(users(res.getAsJsonArray("users"), selfId));
        out.chats.addAll(chats(res.has("chats") ? res.getAsJsonArray("chats") : null, selfId));
        out.count = out.dialogs.size();
        return out;
    }

    /** A page of search results; count is the total number of matches. */
    public static TLRPC.TL_messages_messagesSlice searchResults(JsonObject res, long selfId) {
        TLRPC.TL_messages_messagesSlice out = new TLRPC.TL_messages_messagesSlice();
        for (JsonElement e : res.getAsJsonArray("messages")) {
            out.messages.add(message(e.getAsJsonObject(), selfId, false));
        }
        out.users.addAll(users(res.getAsJsonArray("users"), selfId));
        out.chats.addAll(chats(res.has("chats") ? res.getAsJsonArray("chats") : null, selfId));
        out.count = num(res, "count");
        return out;
    }

    /** Wraps the requester's own events from a response ({events, users, chats}) as Updates. */
    public static TLRPC.TL_updates eventsUpdates(JsonObject res, long selfId) {
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        for (JsonElement e : res.getAsJsonArray("events")) {
            TLRPC.Update u = update(e.getAsJsonObject(), selfId);
            if (u != null) {
                out.updates.add(u);
            }
        }
        out.users.addAll(users(res.getAsJsonArray("users"), selfId));
        out.chats.addAll(chats(res.has("chats") ? res.getAsJsonArray("chats") : null, selfId));
        out.date = (int) (System.currentTimeMillis() / 1000);
        return out;
    }

    public static TLRPC.TL_messages_messages history(JsonObject res, long selfId) {
        TLRPC.TL_messages_messages out = new TLRPC.TL_messages_messages();
        for (JsonElement e : res.getAsJsonArray("messages")) {
            out.messages.add(message(e.getAsJsonObject(), selfId, false));
        }
        out.users.addAll(users(res.getAsJsonArray("users"), selfId));
        out.chats.addAll(chats(res.has("chats") ? res.getAsJsonArray("chats") : null, selfId));
        return out;
    }

    public static TLRPC.TL_updates_state state(JsonObject j) {
        TLRPC.TL_updates_state state = new TLRPC.TL_updates_state();
        state.pts = num(j, "pts");
        state.date = num(j, "date");
        return state;
    }

    /** Turns one server event into a TLRPC update that carries its pts, so the client's gap detection works. */
    public static TLRPC.Update update(JsonObject ev, long selfId) {
        String type = str(ev, "type");
        int pts = num(ev, "pts");
        switch (type) {
            case "new_message": {
                TL_update.TL_updateNewMessage u = new TL_update.TL_updateNewMessage();
                u.message = message(ev.getAsJsonObject("message"), selfId, true);
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            case "read_inbox": {
                TL_update.TL_updateReadHistoryInbox u = new TL_update.TL_updateReadHistoryInbox();
                u.peer = peer(ev.getAsJsonObject("peer"));
                u.max_id = num(ev, "max_id");
                u.still_unread_count = num(ev, "still_unread");
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            case "read_outbox": {
                TL_update.TL_updateReadHistoryOutbox u = new TL_update.TL_updateReadHistoryOutbox();
                u.peer = peer(ev.getAsJsonObject("peer"));
                u.max_id = num(ev, "max_id");
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            case "edit_message": {
                TL_update.TL_updateEditMessage u = new TL_update.TL_updateEditMessage();
                u.message = message(ev.getAsJsonObject("message"), selfId, false);
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            case "pinned_messages": {
                TL_update.TL_updatePinnedMessages u = new TL_update.TL_updatePinnedMessages();
                u.peer = peer(ev.getAsJsonObject("peer"));
                for (JsonElement id : ev.getAsJsonArray("ids")) {
                    u.messages.add(id.getAsInt());
                }
                u.pinned = has(ev, "pinned") && ev.get("pinned").getAsBoolean();
                u.flags = u.pinned ? 1 : 0;
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            case "delete_messages": {
                TL_update.TL_updateDeleteMessages u = new TL_update.TL_updateDeleteMessages();
                for (JsonElement id : ev.getAsJsonArray("ids")) {
                    u.messages.add(id.getAsInt());
                }
                u.pts = pts;
                u.pts_count = 1;
                return u;
            }
            default:
                return null;
        }
    }

    /** Typing and presence carry no pts: they are not part of the synced state. */
    private static TLRPC.Update ephemeralUpdate(JsonObject ev) {
        if ("call".equals(str(ev, "type"))) {
            TL_update.TL_updatePhoneCall u = new TL_update.TL_updatePhoneCall();
            u.phone_call = phoneCall(ev.getAsJsonObject("call"), JamgramSession.userId());
            return u;
        } else if ("call_signal".equals(str(ev, "type"))) {
            TL_update.TL_updatePhoneCallSignalingData u = new TL_update.TL_updatePhoneCallSignalingData();
            u.phone_call_id = lng(ev, "call_id");
            u.data = bytes(ev, "data");
            return u;
        }
        switch (str(ev, "type")) {
            case "typing": {
                TLRPC.SendMessageAction action = "cancel".equals(str(ev, "action"))
                        ? new TLRPC.TL_sendMessageCancelAction() : new TLRPC.TL_sendMessageTypingAction();
                JsonObject peer = ev.getAsJsonObject("peer");
                if ("chat".equals(str(peer, "type"))) {
                    TL_update.TL_updateChatUserTyping u = new TL_update.TL_updateChatUserTyping();
                    u.chat_id = lng(peer, "id");
                    u.from_id = peerUser(lng(ev, "user_id"));
                    u.action = action;
                    return u;
                }
                TL_update.TL_updateUserTyping u = new TL_update.TL_updateUserTyping();
                u.user_id = lng(ev, "user_id");
                u.action = action;
                return u;
            }
            case "presence": {
                TL_update.TL_updateUserStatus u = new TL_update.TL_updateUserStatus();
                u.user_id = lng(ev, "user_id");
                u.status = status(ev.get("online").getAsBoolean(), lng(ev, "last_seen"));
                return u.status == null ? null : u;
            }
            default:
                return null;
        }
    }

    /** Wraps one event (a push, or the response to a group change) as Updates, including the users and chats it mentions. */
    public static TLRPC.TL_updates pushUpdates(JsonObject ev, long selfId) {
        TLRPC.TL_updates updates = new TLRPC.TL_updates();
        if ("message_reactions".equals(str(ev, "type"))) {
            updates.updates.addAll(reactionUpdates(ev));
        } else {
            TLRPC.Update update = update(ev, selfId);
            if (update == null) {
                update = ephemeralUpdate(ev);
            }
            if (update == null) {
                return null;
            }
            updates.updates.add(update);
        }
        updates.users.addAll(users(ev.has("users") ? ev.getAsJsonArray("users") : null, selfId));
        updates.chats.addAll(chats(ev.has("chats") ? ev.getAsJsonArray("chats") : null, selfId));
        updates.date = (int) (System.currentTimeMillis() / 1000);
        return updates;
    }

    /** Builds Updates from the response of a group change ({message, pts, users, chat}) as seen by the requester. */
    public static TLRPC.TL_updates groupChangeUpdates(JsonObject res, long selfId) {
        return responseUpdates(res, "new_message", selfId);
    }

    /** Same for the response to an edit, which the client applies as an updateEditMessage. */
    public static TLRPC.TL_updates responseUpdates(JsonObject res, String eventType, long selfId) {
        JsonObject ev = new JsonObject();
        ev.addProperty("type", eventType);
        ev.addProperty("pts", num(res, "pts"));
        ev.add("message", res.getAsJsonObject("message"));
        if (res.has("users")) {
            ev.add("users", res.get("users"));
        }
        if (res.has("chat")) {
            JsonArray chats = new JsonArray();
            chats.add(res.get("chat"));
            ev.add("chats", chats);
        } else if (res.has("chats")) {
            ev.add("chats", res.get("chats"));
        }
        return pushUpdates(ev, selfId);
    }

    public static TLRPC.updates_Difference difference(JsonObject res, long selfId) {
        JsonArray events = res.getAsJsonArray("events");
        JsonObject state = res.getAsJsonObject("state");
        if (events.size() == 0 && !res.get("has_more").getAsBoolean()) {
            TLRPC.TL_updates_differenceEmpty empty = new TLRPC.TL_updates_differenceEmpty();
            empty.date = num(state, "date");
            empty.seq = 0;
            return empty;
        }
        TLRPC.updates_Difference out;
        if (res.get("has_more").getAsBoolean()) {
            TLRPC.TL_updates_differenceSlice slice = new TLRPC.TL_updates_differenceSlice();
            slice.intermediate_state = state(state);
            out = slice;
        } else {
            TLRPC.TL_updates_difference diff = new TLRPC.TL_updates_difference();
            diff.state = state(state);
            out = diff;
        }
        Set<Integer> seen = new HashSet<>();
        for (JsonElement e : events) {
            JsonObject ev = e.getAsJsonObject();
            if (!seen.add(num(ev, "pts"))) {
                continue;
            }
            if ("new_message".equals(str(ev, "type"))) {
                out.new_messages.add(message(ev.getAsJsonObject("message"), selfId, true));
            } else if ("message_reactions".equals(str(ev, "type"))) {
                out.other_updates.addAll(reactionUpdates(ev));
            } else {
                TLRPC.Update u = update(ev, selfId);
                if (u != null) {
                    out.other_updates.add(u);
                }
            }
        }
        out.users.addAll(users(res.getAsJsonArray("users"), selfId));
        out.chats.addAll(chats(res.has("chats") ? res.getAsJsonArray("chats") : null, selfId));
        return out;
    }
}
