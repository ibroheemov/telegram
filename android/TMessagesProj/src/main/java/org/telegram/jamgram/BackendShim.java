package org.telegram.jamgram;

import android.util.Log;

import com.google.gson.JsonArray;
import com.google.gson.JsonElement;
import com.google.gson.JsonObject;

import org.telegram.messenger.Utilities;
import org.telegram.tgnet.RequestDelegate;
import org.telegram.tgnet.RequestDelegateTimestamp;
import org.telegram.tgnet.TLObject;
import org.telegram.tgnet.TLRPC;
import org.telegram.tgnet.Vector;
import org.telegram.tgnet.tl.TL_account;
import org.telegram.tgnet.tl.TL_phone;
import org.telegram.tgnet.tl.TL_update;

import java.util.ArrayList;
import java.util.HashSet;
import java.util.Set;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;

/**
 * Answers Telegram API requests from the Jamgram REST API instead of MTProto.
 * Requests that are not implemented are logged and answered with an error.
 */
public class BackendShim {

    public static final boolean ENABLED = true;
    private static final String TAG = "JamgramShim";

    // Sends and reads must keep the order the client issued them in; reads may run in parallel.
    private static final ExecutorService ORDERED = Executors.newSingleThreadExecutor();
    private static final ExecutorService PARALLEL = Executors.newFixedThreadPool(4);

    private interface Call {
        TLObject run() throws JamgramApi.ApiException;
    }

    public static boolean handle(int account, TLObject req, RequestDelegate onComplete, RequestDelegateTimestamp onCompleteTimestamp) {
        if (!ENABLED) {
            return false;
        }
        Call call = route(account, req);
        if (call == null) {
            Log.w(TAG, "unhandled request: " + req.getClass().getSimpleName());
            call = () -> {
                throw new JamgramApi.ApiException(400, "JAMGRAM_UNSUPPORTED", "unsupported");
            };
        }
        final Call finalCall = call;
        boolean ordered = req instanceof TLRPC.TL_messages_sendMessage || req instanceof TLRPC.TL_messages_readHistory
                || req instanceof TLRPC.TL_messages_createChat || req instanceof TLRPC.TL_messages_addChatUser
                || req instanceof TLRPC.TL_messages_deleteChatUser || req instanceof TLRPC.TL_messages_editChatTitle
                || req instanceof TLRPC.TL_messages_editMessage || req instanceof TLRPC.TL_messages_deleteMessages
                || req instanceof TLRPC.TL_messages_sendReaction || req instanceof TLRPC.TL_messages_editChatPhoto || req instanceof TLRPC.TL_messages_sendMedia || req instanceof TLRPC.TL_messages_sendMultiMedia
                || req instanceof TLRPC.TL_messages_forwardMessages || req instanceof TLRPC.TL_messages_deleteHistory
                || req instanceof TLRPC.TL_messages_updatePinnedMessage || req instanceof TLRPC.TL_messages_unpinAllMessages;
        (ordered ? ORDERED : PARALLEL).execute(() -> {
            TLObject result = null;
            TLRPC.TL_error error = null;
            try {
                result = runWithRetry(finalCall, ordered);
            } catch (JamgramApi.ApiException e) {
                Log.w(TAG, req.getClass().getSimpleName() + " failed: " + e.status + " " + e.getMessage());
                error = e.toTlError();
                if (e.status == 401) {
                    // The session is gone on the server: sign out like Telegram does for AUTH_KEY_UNREGISTERED.
                    org.telegram.tgnet.ConnectionsManager.forceLogout(account);
                }
            } catch (RuntimeException e) {
                Log.e(TAG, "shim failure for " + req.getClass().getSimpleName(), e);
                error = new JamgramApi.ApiException(500, "internal", String.valueOf(e.getMessage())).toTlError();
            }
            final TLObject finalResult = result;
            final TLRPC.TL_error finalError = error;
            Utilities.stageQueue.postRunnable(() -> {
                if (onComplete != null) {
                    onComplete.run(finalResult, finalError);
                } else if (onCompleteTimestamp != null) {
                    onCompleteTimestamp.run(finalResult, finalError, System.currentTimeMillis());
                }
            });
        });
        return true;
    }

    /**
     * Network failures are retried so that messages sent while offline go out when the connection returns.
     * Sends are idempotent on the server (random_id), so repeating one is safe. Ordered calls hold the queue
     * while they retry, which keeps messages in the order they were written.
     */
    private static TLObject runWithRetry(Call call, boolean ordered) throws JamgramApi.ApiException {
        int maxRetries = ordered ? 8 : 2;
        long delay = 1000;
        for (int attempt = 0; ; attempt++) {
            try {
                return call.run();
            } catch (JamgramApi.ApiException e) {
                if (e.status != -1 || attempt >= maxRetries) {
                    throw e;
                }
                try {
                    Thread.sleep(delay);
                } catch (InterruptedException ie) {
                    Thread.currentThread().interrupt();
                    throw e;
                }
                delay = Math.min(delay * 2, 15000);
            }
        }
    }

    private static Call route(int account, TLObject req) {
        Call mock = mockRoute(account, req);
        if (mock != null) {
            return mock;
        }
        if (req instanceof TLRPC.TL_auth_logOut) {
            return BackendShim::logOut;
        } else if (req instanceof TLRPC.TL_users_getUsers) {
            return () -> getUsers((TLRPC.TL_users_getUsers) req);
        } else if (req instanceof TLRPC.TL_users_getFullUser) {
            return () -> getFullUser((TLRPC.TL_users_getFullUser) req);
        } else if (req instanceof TLRPC.TL_contacts_search) {
            return () -> contactsSearch((TLRPC.TL_contacts_search) req);
        } else if (req instanceof TLRPC.TL_contacts_getContacts) {
            return BackendShim::getContacts;
        } else if (req instanceof TLRPC.TL_messages_getDialogs) {
            return () -> getDialogs((TLRPC.TL_messages_getDialogs) req);
        } else if (req instanceof TLRPC.TL_messages_getPeerDialogs) {
            return () -> getPeerDialogs((TLRPC.TL_messages_getPeerDialogs) req);
        } else if (req instanceof TLRPC.TL_messages_getHistory) {
            return () -> getHistory((TLRPC.TL_messages_getHistory) req);
        } else if (req instanceof TLRPC.TL_messages_sendMessage) {
            return () -> sendMessage((TLRPC.TL_messages_sendMessage) req);
        } else if (req instanceof TLRPC.TL_messages_readHistory) {
            return () -> readHistory((TLRPC.TL_messages_readHistory) req);
        } else if (req instanceof TLRPC.TL_messages_createChat) {
            return () -> createChat((TLRPC.TL_messages_createChat) req);
        } else if (req instanceof TLRPC.TL_messages_addChatUser) {
            return () -> addChatUser((TLRPC.TL_messages_addChatUser) req);
        } else if (req instanceof TLRPC.TL_messages_deleteChatUser) {
            return () -> deleteChatUser((TLRPC.TL_messages_deleteChatUser) req);
        } else if (req instanceof TLRPC.TL_messages_editChatTitle) {
            return () -> editChatTitle((TLRPC.TL_messages_editChatTitle) req);
        } else if (req instanceof TLRPC.TL_messages_getFullChat) {
            return () -> getFullChat((TLRPC.TL_messages_getFullChat) req);
        } else if (req instanceof TLRPC.TL_messages_getChats) {
            return () -> getChats((TLRPC.TL_messages_getChats) req);
        } else if (req instanceof TLRPC.TL_updates_getState) {
            return () -> TlConverter.state(JamgramApi.get("/v1/updates/state", true));
        } else if (req instanceof TLRPC.TL_updates_getDifference) {
            return () -> getDifference((TLRPC.TL_updates_getDifference) req);
        } else if (req instanceof TL_account.updateProfile) {
            return () -> updateProfile((TL_account.updateProfile) req);
        } else if (req instanceof TL_account.checkUsername) {
            return () -> checkUsername((TL_account.checkUsername) req);
        } else if (req instanceof TLRPC.TL_contacts_resolveUsername) {
            return () -> resolveUsername((TLRPC.TL_contacts_resolveUsername) req);
        } else if (req instanceof TL_account.updateUsername) {
            return () -> updateUsername((TL_account.updateUsername) req);
        } else if (req instanceof TL_account.updateStatus) {
            return () -> updateStatus((TL_account.updateStatus) req);
        } else if (req instanceof TLRPC.TL_messages_setTyping) {
            return () -> setTyping((TLRPC.TL_messages_setTyping) req);
        } else if (req instanceof TLRPC.TL_messages_getMessageEditData) {
            return () -> new TLRPC.TL_messages_messageEditData(); // every message is plain text, so there is no caption to edit
        } else if (req instanceof TLRPC.TL_messages_editMessage) {
            return () -> editMessage((TLRPC.TL_messages_editMessage) req);
        } else if (req instanceof TLRPC.TL_messages_deleteMessages) {
            return () -> deleteMessages((TLRPC.TL_messages_deleteMessages) req);
        } else if (req instanceof TL_account.registerDevice) {
            return () -> registerDevice((TL_account.registerDevice) req);
        } else if (req instanceof TLRPC.TL_upload_saveFilePart) {
            TLRPC.TL_upload_saveFilePart part = (TLRPC.TL_upload_saveFilePart) req;
            return keepUploadPart(part.file_id, part.file_part, part.bytes);
        } else if (req instanceof TLRPC.TL_upload_saveBigFilePart) {
            TLRPC.TL_upload_saveBigFilePart part = (TLRPC.TL_upload_saveBigFilePart) req;
            return keepUploadPart(part.file_id, part.file_part, part.bytes);
        } else if (req instanceof TLRPC.TL_messages_uploadMedia) {
            return () -> uploadMedia((TLRPC.TL_messages_uploadMedia) req);
        } else if (req instanceof TLRPC.TL_messages_sendMedia) {
            return () -> sendMedia((TLRPC.TL_messages_sendMedia) req);
        } else if (req instanceof TLRPC.TL_messages_sendMultiMedia) {
            return () -> sendMultiMedia((TLRPC.TL_messages_sendMultiMedia) req);
        } else if (req instanceof TLRPC.TL_messages_getFeaturedStickers || req instanceof TLRPC.TL_messages_getFeaturedEmojiStickers) {
            return TLRPC.TL_messages_featuredStickersNotModified::new;
        } else if (req instanceof TLRPC.TL_messages_getEmojiStickers) {
            return TLRPC.TL_messages_allStickersNotModified::new;
        } else if (req instanceof TLRPC.TL_messages_getArchivedStickers) {
            return TLRPC.TL_messages_archivedStickers::new;
        } else if (req instanceof TLRPC.TL_messages_getStickerSet) {
            return () -> {
                throw new JamgramApi.ApiException(400, "STICKERSET_INVALID", "no sticker sets");
            };
        } else if (req instanceof TLRPC.TL_photos_uploadProfilePhoto) {
            return () -> uploadProfilePhoto((TLRPC.TL_photos_uploadProfilePhoto) req);
        } else if (req instanceof TLRPC.TL_photos_updateProfilePhoto) {
            return BackendShim::removeProfilePhoto;
        } else if (req instanceof TLRPC.TL_photos_getUserPhotos) {
            return () -> getUserPhotos((TLRPC.TL_photos_getUserPhotos) req);
        } else if (req instanceof TLRPC.TL_messages_editChatPhoto) {
            return () -> editChatPhoto((TLRPC.TL_messages_editChatPhoto) req);
        } else if (req instanceof TLRPC.TL_messages_getDhConfig) {
            return BackendShim::getDhConfig;
        } else if (req instanceof TL_phone.requestCall) {
            return () -> requestCall((TL_phone.requestCall) req);
        } else if (req instanceof TL_phone.receivedCall) {
            return () -> callAction("/received", ((TL_phone.receivedCall) req).peer.id, null, TLRPC.TL_boolTrue::new);
        } else if (req instanceof TL_phone.acceptCall) {
            return () -> acceptCall((TL_phone.acceptCall) req);
        } else if (req instanceof TL_phone.confirmCall) {
            return () -> confirmCall((TL_phone.confirmCall) req);
        } else if (req instanceof TL_phone.discardCall) {
            return () -> discardCall((TL_phone.discardCall) req);
        } else if (req instanceof TL_phone.sendSignalingData) {
            return () -> sendSignalingData((TL_phone.sendSignalingData) req);
        } else if (req instanceof TL_phone.getCallConfig) {
            return () -> {
                TLRPC.TL_dataJSON json = new TLRPC.TL_dataJSON();
                json.data = "{}";
                return json;
            };
        } else if (req instanceof TL_phone.setCallRating) {
            return TLRPC.TL_updates::new;
        } else if (req instanceof TL_phone.saveCallDebug) {
            return TLRPC.TL_boolTrue::new;
        } else if (req instanceof TLRPC.TL_messages_getAvailableReactions) {
            return () -> availableReactions((TLRPC.TL_messages_getAvailableReactions) req);
        } else if (req instanceof TLRPC.TL_messages_sendReaction) {
            return () -> sendReaction((TLRPC.TL_messages_sendReaction) req);
        } else if (req instanceof TLRPC.TL_messages_getMessagesReactions) {
            return TLRPC.TL_updates::new;
        } else if (req instanceof TLRPC.TL_messages_getTopReactions || req instanceof TLRPC.TL_messages_getRecentReactions
                || req instanceof TLRPC.TL_messages_getDefaultTagReactions) {
            return TLRPC.TL_messages_reactions::new;
        } else if (req instanceof TLRPC.TL_messages_getMessageReactionsList) {
            return TLRPC.TL_messages_messageReactionsList::new;
        } else if (req instanceof TLRPC.TL_messages_getSavedReactionTags) {
            return TLRPC.TL_messages_savedReactionsTagsNotModified::new;
        } else if (req instanceof TLRPC.TL_upload_getFile) {
            return () -> getFile((TLRPC.TL_upload_getFile) req);
        } else if (req instanceof TL_account.getWebPagePreview) {
            return () -> getWebPagePreview((TL_account.getWebPagePreview) req);
        } else if (req instanceof TLRPC.TL_messages_readMessageContents) {
            return () -> {
                // Listened state of voice messages is not synced yet; nothing changes on the server.
                TLRPC.TL_messages_affectedMessages out = new TLRPC.TL_messages_affectedMessages();
                out.pts = TlConverter.state(JamgramApi.get("/v1/updates/state", true)).pts;
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_getMessages) {
            return () -> getMessages((TLRPC.TL_messages_getMessages) req);
        } else if (req instanceof TLRPC.TL_messages_forwardMessages) {
            return () -> forwardMessages((TLRPC.TL_messages_forwardMessages) req);
        } else if (req instanceof TLRPC.TL_messages_deleteHistory) {
            return () -> deleteHistory((TLRPC.TL_messages_deleteHistory) req);
        } else if (req instanceof TLRPC.TL_messages_search) {
            return () -> search((TLRPC.TL_messages_search) req);
        } else if (req instanceof TLRPC.TL_messages_searchGlobal) {
            return () -> searchGlobal((TLRPC.TL_messages_searchGlobal) req);
        } else if (req instanceof TLRPC.TL_messages_getSearchCounters) {
            return () -> searchCounters((TLRPC.TL_messages_getSearchCounters) req);
        } else if (req instanceof TLRPC.TL_messages_updatePinnedMessage) {
            return () -> updatePinnedMessage((TLRPC.TL_messages_updatePinnedMessage) req);
        } else if (req instanceof TLRPC.TL_messages_unpinAllMessages) {
            return () -> unpinAllMessages((TLRPC.TL_messages_unpinAllMessages) req);
        }
        return null;
    }

    // ---- mock chats: built on this device and answered here, never sent to the server ----

    private static long mockPeer(TLRPC.InputPeer peer) {
        return peer instanceof TLRPC.TL_inputPeerUser && MockChats.isMockUser(peer.user_id) ? peer.user_id : 0;
    }

    private static boolean anyMock(ArrayList<Integer> ids) {
        if (ids != null) {
            for (int id : ids) {
                if (MockChats.isMockMessage(id)) {
                    return true;
                }
            }
        }
        return false;
    }

    private static boolean allMock(ArrayList<Integer> ids) {
        if (ids == null || ids.isEmpty()) {
            return false;
        }
        for (int id : ids) {
            if (!MockChats.isMockMessage(id)) {
                return false;
            }
        }
        return true;
    }

    private static Call mockRefusal(int stringRes) {
        return () -> {
            throw new JamgramApi.ApiException(400, "MOCK_CHAT", org.telegram.messenger.LocaleController.getString(stringRes));
        };
    }

    /**
     * Answers mock-chat requests on the device. Responses carry the current pts with a count of 0, which the client
     * applies at once without touching its sync state with the server.
     */
    private static Call mockRoute(int account, TLObject req) {
        final int pts = org.telegram.messenger.MessagesStorage.getInstance(account).getLastPtsValue();
        if (req instanceof TLRPC.TL_messages_getHistory && mockPeer(((TLRPC.TL_messages_getHistory) req).peer) != 0) {
            TLRPC.TL_messages_getHistory r = (TLRPC.TL_messages_getHistory) req;
            return () -> mockHistory(mockPeer(r.peer), r.offset_id, r.add_offset, r.limit);
        } else if (req instanceof TLRPC.TL_messages_sendMessage && mockPeer(((TLRPC.TL_messages_sendMessage) req).peer) != 0) {
            TLRPC.TL_messages_sendMessage r = (TLRPC.TL_messages_sendMessage) req;
            return () -> {
                MockChats.Message m = MockChats.addOutgoing(mockPeer(r.peer), r.message, null, replyId(r.reply_to));
                if (m == null) {
                    throw new JamgramApi.ApiException(400, "PEER_ID_INVALID", "this mock chat was deleted");
                }
                TLRPC.TL_updateShortSentMessage out = new TLRPC.TL_updateShortSentMessage();
                out.flags = 2;
                out.out = true;
                out.id = m.id;
                out.date = m.date;
                out.pts = pts;
                out.pts_count = 0;
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_sendMedia && mockPeer(((TLRPC.TL_messages_sendMedia) req).peer) != 0) {
            TLRPC.TL_messages_sendMedia r = (TLRPC.TL_messages_sendMedia) req;
            return () -> {
                TLRPC.TL_updates out = mockUpdates();
                mockSend(out, mockPeer(r.peer), r.media, r.message, r.random_id, replyId(r.reply_to), pts);
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_sendMultiMedia && mockPeer(((TLRPC.TL_messages_sendMultiMedia) req).peer) != 0) {
            TLRPC.TL_messages_sendMultiMedia r = (TLRPC.TL_messages_sendMultiMedia) req;
            return () -> {
                TLRPC.TL_updates out = mockUpdates();
                for (TLRPC.TL_inputSingleMedia item : r.multi_media) {
                    mockSend(out, mockPeer(r.peer), item.media, item.message, item.random_id, replyId(r.reply_to), pts);
                }
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_uploadMedia && mockPeer(((TLRPC.TL_messages_uploadMedia) req).peer) != 0) {
            TLRPC.TL_messages_uploadMedia r = (TLRPC.TL_messages_uploadMedia) req;
            return () -> TlConverter.mediaFromJson(mockMedia(r.media), (int) (System.currentTimeMillis() / 1000));
        } else if (req instanceof TLRPC.TL_messages_editMessage && mockPeer(((TLRPC.TL_messages_editMessage) req).peer) != 0) {
            TLRPC.TL_messages_editMessage r = (TLRPC.TL_messages_editMessage) req;
            return () -> {
                MockChats.Message m = MockChats.change(r.id, msg -> {
                    if (r.message != null && msg.call == null) {
                        msg.text = r.message;
                        msg.edited = true;
                    }
                });
                if (m == null) {
                    throw new JamgramApi.ApiException(400, "MESSAGE_ID_INVALID", "message not found");
                }
                TL_update.TL_updateEditMessage u = new TL_update.TL_updateEditMessage();
                u.message = mockMessage(r.id);
                u.pts = pts;
                u.pts_count = 0;
                TLRPC.TL_updates out = mockUpdates();
                out.updates.add(u);
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_updatePinnedMessage && mockPeer(((TLRPC.TL_messages_updatePinnedMessage) req).peer) != 0) {
            TLRPC.TL_messages_updatePinnedMessage r = (TLRPC.TL_messages_updatePinnedMessage) req;
            return () -> {
                MockChats.change(r.id, msg -> msg.pinned = !r.unpin);
                TL_update.TL_updatePinnedMessages u = new TL_update.TL_updatePinnedMessages();
                u.peer = TlConverter.peerUser(mockPeer(r.peer));
                u.messages.add(r.id);
                u.pinned = !r.unpin;
                u.flags = u.pinned ? 1 : 0;
                u.pts = pts;
                u.pts_count = 0;
                TLRPC.TL_updates out = mockUpdates();
                out.updates.add(u);
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_unpinAllMessages && mockPeer(((TLRPC.TL_messages_unpinAllMessages) req).peer) != 0) {
            long peer = mockPeer(((TLRPC.TL_messages_unpinAllMessages) req).peer);
            return () -> {
                MockChats.unpinAll(peer);
                TLRPC.TL_messages_affectedHistory out = new TLRPC.TL_messages_affectedHistory();
                out.pts = pts;
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_sendReaction && mockPeer(((TLRPC.TL_messages_sendReaction) req).peer) != 0) {
            TLRPC.TL_messages_sendReaction r = (TLRPC.TL_messages_sendReaction) req;
            return () -> {
                String emoji = null;
                for (TLRPC.Reaction reaction : r.reaction) {
                    if (reaction instanceof TLRPC.TL_reactionEmoji) {
                        emoji = ((TLRPC.TL_reactionEmoji) reaction).emoticon;
                    }
                }
                final String chosen = emoji;
                MockChats.change(r.msg_id, msg -> msg.myReaction = chosen);
                TLRPC.Message m = mockMessage(r.msg_id);
                TL_update.TL_updateMessageReactions u = new TL_update.TL_updateMessageReactions();
                u.peer = TlConverter.peerUser(mockPeer(r.peer));
                u.msg_id = r.msg_id;
                u.reactions = m != null && m.reactions != null ? m.reactions : new TLRPC.TL_messageReactions();
                TLRPC.TL_updates out = mockUpdates();
                out.updates.add(u);
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_forwardMessages) {
            TLRPC.TL_messages_forwardMessages r = (TLRPC.TL_messages_forwardMessages) req;
            long to = mockPeer(r.to_peer);
            if (to != 0) {
                return () -> mockForwardIn(to, r, pts);
            } else if (anyMock(r.id)) {
                return mockRefusal(org.telegram.messenger.R.string.JamgramMockNoForwardOut);
            }
        } else if (req instanceof TLRPC.TL_messages_readHistory && mockPeer(((TLRPC.TL_messages_readHistory) req).peer) != 0) {
            return () -> affected(pts);
        } else if (req instanceof TLRPC.TL_messages_setTyping && mockPeer(((TLRPC.TL_messages_setTyping) req).peer) != 0) {
            return TLRPC.TL_boolTrue::new;
        } else if (req instanceof TLRPC.TL_users_getFullUser && ((TLRPC.TL_users_getFullUser) req).id instanceof TLRPC.TL_inputUser
                && MockChats.isMockUser(((TLRPC.TL_users_getFullUser) req).id.user_id)) {
            long id = ((TLRPC.TL_users_getFullUser) req).id.user_id;
            return () -> mockFullUser(id);
        } else if (req instanceof TLRPC.TL_photos_getUserPhotos && ((TLRPC.TL_photos_getUserPhotos) req).user_id instanceof TLRPC.TL_inputUser
                && MockChats.isMockUser(((TLRPC.TL_photos_getUserPhotos) req).user_id.user_id)) {
            TLRPC.TL_photos_getUserPhotos r = (TLRPC.TL_photos_getUserPhotos) req;
            return () -> {
                TLRPC.TL_photos_photos out = new TLRPC.TL_photos_photos();
                MockChats.Chat c = MockChats.get(r.user_id.user_id);
                if (c != null) {
                    out.users.add(MockChats.user(c, selfId()));
                    JsonObject avatar = c.avatarId != 0 ? MockChats.mediaInfo(c.avatarId) : null;
                    if (avatar != null && r.offset == 0) {
                        out.photos.add(TlConverter.photoMedia(c.avatarId, avatar.get("width").getAsInt(), avatar.get("height").getAsInt(),
                                avatar.get("size").getAsInt(), (int) (System.currentTimeMillis() / 1000)).photo);
                    }
                }
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_search && mockPeer(((TLRPC.TL_messages_search) req).peer) != 0) {
            TLRPC.TL_messages_search r = (TLRPC.TL_messages_search) req;
            return () -> mockSearch(mockPeer(r.peer), r);
        } else if (req instanceof TLRPC.TL_messages_getMessages && allMock(((TLRPC.TL_messages_getMessages) req).id)) {
            ArrayList<Integer> ids = ((TLRPC.TL_messages_getMessages) req).id;
            return () -> mockMessages(ids);
        } else if (req instanceof TLRPC.TL_messages_deleteMessages && allMock(((TLRPC.TL_messages_deleteMessages) req).id)) {
            ArrayList<Integer> ids = ((TLRPC.TL_messages_deleteMessages) req).id;
            return () -> {
                MockChats.deleteMessages(ids);
                return affected(pts);
            };
        } else if (req instanceof TLRPC.TL_messages_deleteHistory && mockPeer(((TLRPC.TL_messages_deleteHistory) req).peer) != 0) {
            TLRPC.TL_messages_deleteHistory r = (TLRPC.TL_messages_deleteHistory) req;
            return () -> {
                if (r.just_clear) {
                    MockChats.clearHistory(mockPeer(r.peer));
                } else {
                    MockChats.delete(mockPeer(r.peer));
                }
                TLRPC.TL_messages_affectedHistory out = new TLRPC.TL_messages_affectedHistory();
                out.pts = pts;
                return out;
            };
        } else if (req instanceof TLRPC.TL_messages_getSearchCounters && mockPeer(((TLRPC.TL_messages_getSearchCounters) req).peer) != 0) {
            TLRPC.TL_messages_getSearchCounters r = (TLRPC.TL_messages_getSearchCounters) req;
            return () -> {
                Vector<TLRPC.TL_messages_searchCounter> out = new Vector<>(TLRPC.TL_messages_searchCounter::TLdeserialize);
                MockChats.Chat c = MockChats.get(mockPeer(r.peer));
                for (TLRPC.MessagesFilter f : r.filters) {
                    TLRPC.TL_messages_searchCounter counter = new TLRPC.TL_messages_searchCounter();
                    counter.filter = f;
                    String filter = searchFilter(f);
                    if (c != null && filter != null) {
                        counter.count = mockMatches(c, "", filter, 0).size();
                    }
                    out.objects.add(counter);
                }
                return out;
            };
        } else if (req instanceof TL_phone.requestCall && ((TL_phone.requestCall) req).user_id instanceof TLRPC.TL_inputUser
                && MockChats.isMockUser(((TL_phone.requestCall) req).user_id.user_id)) {
            return mockRefusal(org.telegram.messenger.R.string.JamgramMockNoCalls);
        }
        return null;
    }

    private static int replyId(TLRPC.InputReplyTo replyTo) {
        return replyTo instanceof TLRPC.TL_inputReplyToMessage && replyTo.reply_to_peer_id == null ? replyTo.reply_to_msg_id : 0;
    }

    private static TLRPC.TL_updates mockUpdates() {
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        out.date = (int) (System.currentTimeMillis() / 1000);
        return out;
    }

    /** The stored version of a mock message as the client models it. */
    private static TLRPC.Message mockMessage(int id) {
        MockChats.Chat c = MockChats.chatWithMessage(id);
        return c == null ? null : MockChats.message(c, c.find(id), selfId());
    }

    /** Adds a sent message to the response the way a server send does: its id for the random id, then the message. */
    private static void addMockSent(TLRPC.TL_updates out, long peer, MockChats.Message m, long randomId, int pts) {
        TL_update.TL_updateMessageID idUpdate = new TL_update.TL_updateMessageID();
        idUpdate.id = m.id;
        idUpdate.random_id = randomId;
        out.updates.add(idUpdate);
        TL_update.TL_updateNewMessage newMessage = new TL_update.TL_updateNewMessage();
        newMessage.message = MockChats.message(MockChats.get(peer), m, selfId());
        newMessage.pts = pts;
        newMessage.pts_count = 0;
        out.updates.add(newMessage);
    }

    private static void mockSend(TLRPC.TL_updates out, long peer, TLRPC.InputMedia media, String caption, long randomId, int replyTo, int pts) throws JamgramApi.ApiException {
        // A link preview would ask the server to fetch the page, so mock chats keep links as plain text.
        JsonObject info = media instanceof TLRPC.TL_inputMediaWebPage ? null : mockMedia(media);
        MockChats.Message m = MockChats.addOutgoing(peer, caption, info, replyTo);
        if (m == null) {
            throw new JamgramApi.ApiException(400, "PEER_ID_INVALID", "this mock chat was deleted");
        }
        addMockSent(out, peer, m, randomId, pts);
    }

    /** Stores what the client uploaded for a mock chat on the device (or finds a file stored before, for albums). */
    private static JsonObject mockMedia(TLRPC.InputMedia media) throws JamgramApi.ApiException {
        if (media instanceof TLRPC.TL_inputMediaPhoto || media instanceof TLRPC.TL_inputMediaDocument) {
            long id = media instanceof TLRPC.TL_inputMediaPhoto ? ((TLRPC.TL_inputMediaPhoto) media).id.id : ((TLRPC.TL_inputMediaDocument) media).id.id;
            JsonObject info = MockChats.isMockMedia(id) ? MockChats.mediaInfo(id) : null;
            if (info == null) {
                throw new JamgramApi.ApiException(400, "MEDIA_INVALID", "file not found");
            }
            return info;
        }
        TLRPC.InputFile file;
        String mime;
        String name = null;
        boolean asFile = false;
        JsonObject extra = new JsonObject();
        if (media instanceof TLRPC.TL_inputMediaUploadedPhoto) {
            file = ((TLRPC.TL_inputMediaUploadedPhoto) media).file;
            mime = "image/jpeg";
        } else if (media instanceof TLRPC.TL_inputMediaUploadedDocument) {
            TLRPC.TL_inputMediaUploadedDocument doc = (TLRPC.TL_inputMediaUploadedDocument) media;
            file = doc.file;
            mime = doc.mime_type;
            asFile = doc.force_file;
            for (TLRPC.DocumentAttribute attr : doc.attributes) {
                if (attr instanceof TLRPC.TL_documentAttributeFilename) {
                    name = attr.file_name;
                } else if (attr instanceof TLRPC.TL_documentAttributeVideo && attr.round_message) {
                    extra.addProperty("round", true);
                } else if (attr instanceof TLRPC.TL_documentAttributeAudio && attr.voice) {
                    extra.addProperty("voice", true);
                    extra.addProperty("duration", (int) Math.round(attr.duration));
                    if (attr.waveform != null) {
                        extra.addProperty("waveform", android.util.Base64.encodeToString(attr.waveform, android.util.Base64.NO_WRAP));
                    }
                }
            }
            if (extra.has("voice") && (mime == null || !mime.startsWith("audio/"))) {
                mime = "audio/ogg";
            }
        } else {
            throw new JamgramApi.ApiException(400, "MEDIA_INVALID", "this kind of attachment is not supported");
        }
        java.io.File assembled = new java.io.File(org.telegram.messenger.ApplicationLoader.applicationContext.getCacheDir(), "jamgram_mock_upload_" + file.id);
        try {
            java.util.List<java.io.File> parts = new ArrayList<>();
            uploadBody(file, parts); // checks that every part arrived
            try (java.io.OutputStream out = new java.io.FileOutputStream(assembled)) {
                for (java.io.File part : parts) {
                    out.write(java.nio.file.Files.readAllBytes(part.toPath()));
                }
            }
            JsonObject info = MockChats.storeFile(assembled, mime, name, asFile);
            if (extra.size() > 0) {
                info = MockChats.annotate(info.get("id").getAsLong(), extra);
            }
            forgetUpload(file);
            return info;
        } catch (java.io.IOException e) {
            throw new JamgramApi.ApiException(500, "UPLOAD_FAILED", String.valueOf(e.getMessage()));
        } finally {
            //noinspection ResultOfMethodCallIgnored
            assembled.delete();
        }
    }

    /** Copies messages into a mock chat: from another mock chat, or from a real chat (read from the server, kept here). */
    private static TLObject mockForwardIn(long to, TLRPC.TL_messages_forwardMessages req, int pts) throws JamgramApi.ApiException {
        TLRPC.TL_updates out = mockUpdates();
        ArrayList<Integer> real = new ArrayList<>();
        for (int id : req.id) {
            if (!MockChats.isMockMessage(id)) {
                real.add(id);
            }
        }
        java.util.Map<Integer, JsonObject> realMessages = new java.util.HashMap<>();
        if (!real.isEmpty()) {
            StringBuilder ids = new StringBuilder();
            for (int id : real) {
                ids.append(ids.length() == 0 ? "" : ",").append(id);
            }
            JsonObject res = JamgramApi.get("/v1/messages/by-ids?ids=" + ids, true);
            for (com.google.gson.JsonElement e : res.getAsJsonArray("messages")) {
                realMessages.put(e.getAsJsonObject().get("id").getAsInt(), e.getAsJsonObject());
            }
            out.users.addAll(TlConverter.users(res.getAsJsonArray("users"), selfId())); // authors named in the copies
        }
        for (int i = 0; i < req.id.size(); i++) {
            int id = req.id.get(i);
            MockChats.Message source;
            long author;
            int authorDate;
            if (MockChats.isMockMessage(id)) {
                MockChats.Chat from = MockChats.chatWithMessage(id);
                MockChats.Message m = from == null ? null : from.find(id);
                if (m == null || m.call != null) {
                    continue;
                }
                source = m;
                author = m.fwdDate != 0 ? m.fwdFromId : m.out ? selfId() : from.userId;
                authorDate = m.fwdDate != 0 ? m.fwdDate : m.date;
            } else {
                JsonObject j = realMessages.get(id);
                if (j == null || j.has("service")) {
                    continue;
                }
                source = new MockChats.Message();
                source.text = j.has("text") ? j.get("text").getAsString() : "";
                source.media = j.has("media") ? j.getAsJsonObject("media") : null;
                JsonObject fwd = j.has("fwd_from") ? j.getAsJsonObject("fwd_from") : null;
                author = fwd != null ? fwd.get("from_id").getAsLong() : j.get("from_id").getAsLong();
                authorDate = fwd != null ? fwd.get("date").getAsInt() : j.get("date").getAsInt();
            }
            MockChats.Message copy = MockChats.addForwarded(to, source, req.drop_author ? 0 : author, req.drop_author ? 0 : authorDate);
            if (copy != null) {
                addMockSent(out, to, copy, req.random_id.get(i), pts);
            }
        }
        return out;
    }

    private static TLRPC.TL_messages_affectedMessages affected(int pts) {
        TLRPC.TL_messages_affectedMessages out = new TLRPC.TL_messages_affectedMessages();
        out.pts = pts;
        out.pts_count = 0;
        return out;
    }

    private static TLRPC.TL_messages_messages mockPage(MockChats.Chat c, java.util.List<MockChats.Message> newestFirst) {
        TLRPC.TL_messages_messages out = new TLRPC.TL_messages_messages();
        long self = selfId();
        for (MockChats.Message m : newestFirst) {
            out.messages.add(MockChats.message(c, m, self));
        }
        out.users.add(MockChats.user(c, self));
        return out;
    }

    private static TLObject mockHistory(long userId, int offsetId, int addOffset, int limit) {
        MockChats.Chat c = MockChats.get(userId);
        if (c == null || addOffset < 0) {
            return c == null ? new TLRPC.TL_messages_messages() : mockPage(c, new ArrayList<>());
        }
        limit = Math.max(1, Math.min(limit == 0 ? 50 : limit, 100));
        ArrayList<MockChats.Message> page = new ArrayList<>();
        for (int i = c.messages.size() - 1; i >= 0 && page.size() < limit; i--) {
            MockChats.Message m = c.messages.get(i);
            if (offsetId == 0 || m.id < offsetId) {
                page.add(m);
            }
        }
        return mockPage(c, page);
    }

    /** Messages of a mock chat that match a search, newest first; filter is one of searchFilter's names. */
    private static ArrayList<MockChats.Message> mockMatches(MockChats.Chat c, String query, String filter, int offsetId) {
        String q = query == null ? "" : query.trim().toLowerCase();
        ArrayList<MockChats.Message> hits = new ArrayList<>();
        for (int i = c.messages.size() - 1; i >= 0; i--) {
            MockChats.Message m = c.messages.get(i);
            String type = m.media == null || !m.media.has("type") ? "" : m.media.get("type").getAsString();
            boolean kind;
            switch (filter) {
                case "photo": kind = type.equals("photo"); break;
                case "video": kind = type.equals("video"); break;
                case "photo_video": kind = type.equals("photo") || type.equals("video"); break;
                case "document": kind = type.equals("document"); break;
                case "pinned": kind = m.pinned; break;
                default: kind = m.call == null;
            }
            if (kind && (offsetId == 0 || m.id < offsetId) && m.text.toLowerCase().contains(q)) {
                hits.add(m);
            }
        }
        return hits;
    }

    private static TLObject mockSearch(long userId, TLRPC.TL_messages_search req) {
        MockChats.Chat c = MockChats.get(userId);
        String filter = searchFilter(req.filter);
        if (c == null || filter == null || req.from_id != null || req.add_offset < 0) {
            return new TLRPC.TL_messages_messages();
        }
        ArrayList<MockChats.Message> hits = mockMatches(c, req.q, filter, req.offset_id);
        TLRPC.TL_messages_messages page = mockPage(c, hits);
        TLRPC.TL_messages_messagesSlice out = new TLRPC.TL_messages_messagesSlice();
        out.messages.addAll(page.messages);
        out.users.addAll(page.users);
        out.count = hits.size();
        return out;
    }

    private static TLObject mockMessages(ArrayList<Integer> ids) {
        TLRPC.TL_messages_messages out = new TLRPC.TL_messages_messages();
        long self = selfId();
        for (MockChats.Chat c : MockChats.all()) {
            boolean any = false;
            for (MockChats.Message m : c.messages) {
                if (ids.contains(m.id)) {
                    out.messages.add(MockChats.message(c, m, self));
                    any = true;
                }
            }
            if (any) {
                out.users.add(MockChats.user(c, self));
            }
        }
        return out;
    }

    private static TLObject mockFullUser(long id) throws JamgramApi.ApiException {
        MockChats.Chat c = MockChats.get(id);
        if (c == null) {
            throw new JamgramApi.ApiException(400, "USER_ID_INVALID", "this mock chat was deleted");
        }
        TLRPC.User user = MockChats.user(c, selfId());
        TLRPC.TL_userFull full = new TLRPC.TL_userFull();
        full.id = id;
        full.user = user;
        full.about = "";
        full.can_pin_message = true;
        full.flags |= 1 << 7;
        full.settings = new TLRPC.TL_peerSettings();
        full.notify_settings = new TLRPC.TL_peerNotifySettings();
        if (c.avatarId != 0) {
            JsonObject avatar = MockChats.mediaInfo(c.avatarId);
            if (avatar != null) {
                full.profile_photo = TlConverter.photoMedia(c.avatarId, avatar.get("width").getAsInt(), avatar.get("height").getAsInt(),
                        avatar.get("size").getAsInt(), (int) (System.currentTimeMillis() / 1000)).photo;
                full.flags |= 4;
            }
        }
        TLRPC.TL_users_userFull out = new TLRPC.TL_users_userFull();
        out.full_user = full;
        out.users.add(user);
        return out;
    }

    /** Serves a byte range of a file stored for a mock chat. */
    private static TLObject mockFile(long id, boolean thumb, long offset, int limit) throws JamgramApi.ApiException {
        if (thumb) {
            JsonObject info = MockChats.mediaInfo(id);
            if (info == null || !info.has("thumb_id")) {
                throw new JamgramApi.ApiException(400, "LOCATION_INVALID", "no preview");
            }
            id = info.get("thumb_id").getAsLong();
        }
        java.io.File f = MockChats.mediaFile(id);
        try (java.io.RandomAccessFile raf = new java.io.RandomAccessFile(f, "r")) {
            long start = Math.min(offset, raf.length());
            int length = (int) Math.max(0, Math.min(limit, raf.length() - start));
            byte[] data = new byte[length];
            raf.seek(start);
            raf.readFully(data);
            return fileResult(data, 0, length);
        } catch (java.io.IOException e) {
            throw new JamgramApi.ApiException(400, "LOCATION_INVALID", "file not found");
        }
    }

    // ---- auth (sign-in is handled by JamgramLoginActivity, which talks to the API directly) ----

    private static TLObject logOut() throws JamgramApi.ApiException {
        try {
            JamgramApi.post("/v1/auth/logout", null, true);
        } finally {
            JamgramRealtime.stop();
            JamgramSession.clear();
        }
        return new TLRPC.TL_auth_loggedOut();
    }

    // ---- users ----

    private static long selfId() {
        return JamgramSession.userId();
    }

    private static long inputUserId(TLRPC.InputUser input) {
        return input instanceof TLRPC.TL_inputUserSelf ? selfId() : input.user_id;
    }

    /** Converts an input peer to the server's {"type", "id"} form; only users and basic groups exist. */
    private static JsonObject peerJson(TLRPC.InputPeer peer) throws JamgramApi.ApiException {
        JsonObject j = new JsonObject();
        if (peer instanceof TLRPC.TL_inputPeerUser) {
            j.addProperty("type", "user");
            j.addProperty("id", peer.user_id);
        } else if (peer instanceof TLRPC.TL_inputPeerChat) {
            j.addProperty("type", "chat");
            j.addProperty("id", peer.chat_id);
        } else {
            throw new JamgramApi.ApiException(400, "PEER_ID_INVALID", "only user and group chats are supported");
        }
        return j;
    }

    private static ArrayList<TLRPC.User> fetchUsers(Set<Long> ids) throws JamgramApi.ApiException {
        ids.removeIf(MockChats::isMockUser); // mock people exist only on this device
        if (ids.isEmpty()) {
            return new ArrayList<>();
        }
        StringBuilder sb = new StringBuilder();
        for (long id : ids) {
            sb.append(sb.length() == 0 ? "" : ",").append(id);
        }
        JsonObject res = JamgramApi.get("/v1/users?ids=" + sb, true);
        ArrayList<TLRPC.User> users = TlConverter.users(res.getAsJsonArray("users"), selfId());
        if (ids.contains(selfId()) && !containsUser(users, selfId())) {
            users.add(TlConverter.user(JamgramApi.get("/v1/me", true), selfId()));
        }
        return users;
    }

    private static boolean containsUser(ArrayList<TLRPC.User> users, long id) {
        for (TLRPC.User u : users) {
            if (u.id == id) {
                return true;
            }
        }
        return false;
    }

    private static TLObject getUsers(TLRPC.TL_users_getUsers req) throws JamgramApi.ApiException {
        Set<Long> ids = new HashSet<>();
        Vector<TLRPC.User> out = new Vector<>(TLRPC.User::TLdeserialize);
        for (TLRPC.InputUser input : req.id) {
            long id = inputUserId(input);
            if (MockChats.isMockUser(id)) {
                MockChats.Chat c = MockChats.get(id);
                if (c != null) {
                    out.objects.add(MockChats.user(c, selfId()));
                }
            } else {
                ids.add(id);
            }
        }
        out.objects.addAll(fetchUsers(ids));
        return out;
    }

    private static TLObject getFullUser(TLRPC.TL_users_getFullUser req) throws JamgramApi.ApiException {
        long id = inputUserId(req.id);
        Set<Long> ids = new HashSet<>();
        ids.add(id);
        ArrayList<TLRPC.User> users = fetchUsers(ids);
        if (users.isEmpty()) {
            throw new JamgramApi.ApiException(400, "USER_ID_INVALID", "user not found");
        }
        JsonObject me = id == selfId() ? JamgramApi.get("/v1/me", true) : null;
        TLRPC.TL_userFull full = new TLRPC.TL_userFull();
        full.id = id;
        full.user = users.get(0);
        full.about = me != null && me.has("bio") ? me.get("bio").getAsString() : "";
        full.phone_calls_available = id != selfId();
        full.flags |= 16;
        if (id != selfId()) {
            full.can_pin_message = true; // pins in private chats are shared by both sides
            full.flags |= 1 << 7;
        }
        full.settings = new TLRPC.TL_peerSettings();
        full.notify_settings = new TLRPC.TL_peerNotifySettings();
        TLRPC.TL_users_userFull out = new TLRPC.TL_users_userFull();
        out.full_user = full;
        out.users.addAll(users);
        return out;
    }

    private static TLObject getContacts() throws JamgramApi.ApiException {
        TLRPC.TL_contacts_contacts out = new TLRPC.TL_contacts_contacts();
        for (TLRPC.User u : TlConverter.users(JamgramApi.get("/v1/contacts", true).getAsJsonArray("users"), selfId())) {
            u.contact = true;
            u.mutual_contact = true;
            TLRPC.TL_contact contact = new TLRPC.TL_contact();
            contact.user_id = u.id;
            contact.mutual = true;
            out.contacts.add(contact);
            out.users.add(u);
        }
        return out;
    }

    private static TLObject contactsSearch(TLRPC.TL_contacts_search req) throws JamgramApi.ApiException {
        TLRPC.TL_contacts_found out = new TLRPC.TL_contacts_found();
        String q = req.q == null ? "" : req.q.trim();
        if (q.startsWith("@")) {
            q = q.substring(1);
        }
        if (q.length() < 2) {
            return out;
        }
        JsonObject res = JamgramApi.get("/v1/users/search?q=" + java.net.URLEncoder.encode(q), true);
        ArrayList<TLRPC.User> users = TlConverter.users(res.getAsJsonArray("users"), selfId());
        for (TLRPC.User u : users) {
            out.results.add(TlConverter.peerUser(u.id));
        }
        out.users.addAll(users);
        return out;
    }

    private static TLObject updateProfile(TL_account.updateProfile req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        if ((req.flags & 1) != 0) {
            body.addProperty("first_name", req.first_name);
        }
        if ((req.flags & 2) != 0) {
            body.addProperty("last_name", req.last_name);
        }
        if ((req.flags & 4) != 0) {
            body.addProperty("bio", req.about);
        }
        return TlConverter.user(JamgramApi.patch("/v1/me", body, true), selfId());
    }

    private static String plainUsername(String username) {
        String name = username == null ? "" : username.trim();
        return name.startsWith("@") ? name.substring(1) : name;
    }

    /** The server answers 200 when the name is free; "taken" and "invalid" arrive as the errors the username screen expects. */
    private static TLObject checkUsername(TL_account.checkUsername req) throws JamgramApi.ApiException {
        JamgramApi.get("/v1/username/check?username=" + java.net.URLEncoder.encode(plainUsername(req.username)), true);
        return new TLRPC.TL_boolTrue();
    }

    /** Opening @name (a link, or a typed handle) finds exactly that user. */
    private static TLObject resolveUsername(TLRPC.TL_contacts_resolveUsername req) throws JamgramApi.ApiException {
        String name = plainUsername(req.username);
        if (name.length() >= 2) {
            JsonObject res = JamgramApi.get("/v1/users/search?q=" + java.net.URLEncoder.encode(name), true);
            for (TLRPC.User u : TlConverter.users(res.getAsJsonArray("users"), selfId())) {
                if (name.equalsIgnoreCase(u.username)) {
                    TLRPC.TL_contacts_resolvedPeer out = new TLRPC.TL_contacts_resolvedPeer();
                    out.peer = TlConverter.peerUser(u.id);
                    out.users.add(u);
                    return out;
                }
            }
        }
        throw new JamgramApi.ApiException(400, "USERNAME_NOT_OCCUPIED", "no such user");
    }

    private static TLObject updateUsername(TL_account.updateUsername req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("username", req.username);
        return TlConverter.user(JamgramApi.patch("/v1/me", body, true), selfId());
    }

    // ---- messaging ----

    private static TLObject getDialogs(TLRPC.TL_messages_getDialogs req) throws JamgramApi.ApiException {
        // The server returns the most recent dialogs in one page; a follow-up page request means the end was reached.
        if (req.offset_id != 0 || req.offset_date != 0) {
            return new TLRPC.TL_messages_dialogs();
        }
        int limit = Math.max(1, Math.min(req.limit == 0 ? 50 : req.limit, 100));
        TLRPC.TL_messages_dialogs out = TlConverter.dialogs(JamgramApi.get("/v1/dialogs?limit=" + limit, true), selfId());
        TLRPC.TL_messages_dialogs mock = MockChats.dialogs(selfId());
        out.dialogs.addAll(mock.dialogs);
        out.messages.addAll(mock.messages);
        out.users.addAll(mock.users);
        out.count = out.dialogs.size();
        return out;
    }

    private static TLObject getPeerDialogs(TLRPC.TL_messages_getPeerDialogs req) throws JamgramApi.ApiException {
        Set<Long> wanted = new HashSet<>();
        for (TLRPC.InputDialogPeer p : req.peers) {
            if (p instanceof TLRPC.TL_inputDialogPeer) {
                TLRPC.InputPeer peer = ((TLRPC.TL_inputDialogPeer) p).peer;
                if (peer instanceof TLRPC.TL_inputPeerUser) {
                    wanted.add(peer.user_id);
                } else if (peer instanceof TLRPC.TL_inputPeerChat) {
                    wanted.add(-peer.chat_id);
                }
            }
        }
        TLRPC.TL_messages_dialogs all;
        boolean mockOnly = !wanted.isEmpty() && wanted.stream().allMatch(MockChats::isMockUser);
        if (mockOnly) {
            all = new TLRPC.TL_messages_dialogs(); // only mock chats: the server has nothing to add
        } else {
            all = TlConverter.dialogs(JamgramApi.get("/v1/dialogs?limit=100", true), selfId());
        }
        TLRPC.TL_messages_dialogs mock = MockChats.dialogs(selfId());
        all.dialogs.addAll(mock.dialogs);
        all.messages.addAll(mock.messages);
        all.users.addAll(mock.users);
        TLRPC.TL_messages_peerDialogs out = new TLRPC.TL_messages_peerDialogs();
        for (int i = 0; i < all.dialogs.size(); i++) {
            TLRPC.Peer dp = all.dialogs.get(i).peer;
            if (wanted.contains(dp.chat_id != 0 ? -dp.chat_id : dp.user_id)) {
                out.dialogs.add(all.dialogs.get(i));
                out.messages.add(all.messages.get(i));
            }
        }
        out.users.addAll(all.users);
        out.chats.addAll(all.chats);
        if (mockOnly) {
            out.state = new TLRPC.TL_updates_state();
            out.state.pts = org.telegram.messenger.MessagesStorage.getInstance(org.telegram.messenger.UserConfig.selectedAccount).getLastPtsValue();
            out.state.date = (int) (System.currentTimeMillis() / 1000);
        } else {
            out.state = TlConverter.state(JamgramApi.get("/v1/updates/state", true));
        }
        return out;
    }

    private static TLObject getHistory(TLRPC.TL_messages_getHistory req) throws JamgramApi.ApiException {
        JsonObject peer = peerJson(req.peer);
        // Loading messages newer than an id (add_offset < 0) is not supported yet.
        if (req.add_offset < 0) {
            return new TLRPC.TL_messages_messages();
        }
        int limit = Math.max(1, Math.min(req.limit == 0 ? 50 : req.limit, 100));
        String path = "/v1/messages?peer_type=" + peer.get("type").getAsString() + "&peer_id=" + peer.get("id").getAsLong()
                + "&limit=" + limit + (req.offset_id > 0 ? "&offset_id=" + req.offset_id : "");
        return TlConverter.history(JamgramApi.get(path, true), selfId());
    }

    private static TLObject sendMessage(TLRPC.TL_messages_sendMessage req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        body.addProperty("text", req.message);
        body.addProperty("random_id", req.random_id);
        addReplyTo(body, req.reply_to);
        JsonObject res = JamgramApi.post("/v1/messages", body, true);
        JsonObject msg = res.getAsJsonObject("message");

        TLRPC.TL_updateShortSentMessage out = new TLRPC.TL_updateShortSentMessage();
        out.flags = 2;
        out.out = true;
        out.id = msg.get("id").getAsInt();
        out.pts = res.get("pts").getAsInt();
        out.pts_count = 1;
        out.date = msg.get("date").getAsInt();
        return out;
    }

    /** Replies within the same chat; quotes and replies to other chats are sent as plain replies or dropped. */
    private static void addReplyTo(JsonObject body, TLRPC.InputReplyTo replyTo) {
        if (replyTo instanceof TLRPC.TL_inputReplyToMessage && replyTo.reply_to_peer_id == null && replyTo.reply_to_msg_id > 0) {
            body.addProperty("reply_to", replyTo.reply_to_msg_id);
        }
    }

    private static TLObject getMessages(TLRPC.TL_messages_getMessages req) throws JamgramApi.ApiException {
        if (req.id.isEmpty()) {
            return new TLRPC.TL_messages_messages();
        }
        StringBuilder ids = new StringBuilder();
        for (int i = 0; i < Math.min(req.id.size(), 100); i++) {
            ids.append(i == 0 ? "" : ",").append(req.id.get(i));
        }
        return TlConverter.history(JamgramApi.get("/v1/messages/by-ids?ids=" + ids, true), selfId());
    }

    private static TLObject forwardMessages(TLRPC.TL_messages_forwardMessages req) throws JamgramApi.ApiException {
        JsonArray ids = new JsonArray();
        JsonArray randomIds = new JsonArray();
        for (int i = 0; i < req.id.size(); i++) {
            ids.add(req.id.get(i));
            randomIds.add(req.random_id.get(i));
        }
        JsonObject body = new JsonObject();
        if (searchablePeer(req.from_peer)) { // the client sends an empty peer: message ids are unique per user
            body.add("from_peer", peerJson(req.from_peer));
        }
        body.add("to_peer", peerJson(req.to_peer));
        body.add("ids", ids);
        body.add("random_ids", randomIds);
        body.addProperty("drop_author", req.drop_author);
        JsonObject res = JamgramApi.post("/v1/messages/forward", body, true);
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        out.date = (int) (System.currentTimeMillis() / 1000);
        for (JsonElement e : res.getAsJsonArray("results")) {
            JsonObject r = e.getAsJsonObject();
            r.add("users", res.get("users"));
            r.add("chats", res.get("chats"));
            addSent(out, r, r.get("random_id").getAsLong());
        }
        return out;
    }

    private static TLRPC.TL_messages_affectedHistory affectedHistory(JsonObject res) {
        TLRPC.TL_messages_affectedHistory out = new TLRPC.TL_messages_affectedHistory();
        out.pts = res.get("pts").getAsInt();
        out.pts_count = res.getAsJsonArray("events").size();
        out.offset = 0; // the server removes everything in one go
        return out;
    }

    private static TLObject deleteHistory(TLRPC.TL_messages_deleteHistory req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        body.addProperty("max_id", Math.max(0, req.max_id));
        body.addProperty("revoke", req.revoke);
        return affectedHistory(JamgramApi.post("/v1/messages/delete-history", body, true));
    }

    /** The server's name for a Telegram search filter, or null when it has no such messages (voice, links, ...). */
    private static String searchFilter(TLRPC.MessagesFilter f) {
        if (f == null || f instanceof TLRPC.TL_inputMessagesFilterEmpty) {
            return "";
        } else if (f instanceof TLRPC.TL_inputMessagesFilterPhotos) {
            return "photo";
        } else if (f instanceof TLRPC.TL_inputMessagesFilterVideo) {
            return "video";
        } else if (f instanceof TLRPC.TL_inputMessagesFilterPhotoVideo) {
            return "photo_video";
        } else if (f instanceof TLRPC.TL_inputMessagesFilterDocument) {
            return "document";
        } else if (f instanceof TLRPC.TL_inputMessagesFilterPinned) {
            return "pinned";
        }
        return null;
    }

    private static TLRPC.TL_messages_messagesSlice runSearch(JsonObject peer, String q, String filter, int offsetId, int limit) throws JamgramApi.ApiException {
        StringBuilder path = new StringBuilder("/v1/messages/search?limit=").append(Math.max(1, Math.min(limit == 0 ? 50 : limit, 100)));
        if (peer != null) {
            path.append("&peer_type=").append(peer.get("type").getAsString()).append("&peer_id=").append(peer.get("id").getAsLong());
        }
        if (q != null && !q.trim().isEmpty()) {
            path.append("&q=").append(android.net.Uri.encode(q.trim()));
        }
        if (!filter.isEmpty()) {
            path.append("&filter=").append(filter);
        }
        if (offsetId > 0) {
            path.append("&offset_id=").append(offsetId);
        }
        return TlConverter.searchResults(JamgramApi.get(path.toString(), true), selfId());
    }

    private static boolean searchablePeer(TLRPC.InputPeer peer) {
        return peer instanceof TLRPC.TL_inputPeerUser || peer instanceof TLRPC.TL_inputPeerChat;
    }

    private static TLObject search(TLRPC.TL_messages_search req) throws JamgramApi.ApiException {
        String filter = searchFilter(req.filter);
        // Newer-than paging (add_offset < 0), searches by sender and unsupported peers or filters find nothing.
        if (filter == null || req.add_offset < 0 || req.from_id != null || !searchablePeer(req.peer)) {
            return new TLRPC.TL_messages_messages();
        }
        return runSearch(peerJson(req.peer), req.q, filter, req.offset_id, req.limit);
    }

    private static TLObject searchGlobal(TLRPC.TL_messages_searchGlobal req) throws JamgramApi.ApiException {
        String filter = searchFilter(req.filter);
        if (filter == null || req.q == null || req.q.trim().isEmpty() || req.broadcasts_only) {
            return new TLRPC.TL_messages_messages();
        }
        TLRPC.TL_messages_messagesSlice out = runSearch(null, req.q, filter, req.offset_id, req.limit);
        if (req.users_only || req.groups_only) {
            for (int i = out.messages.size() - 1; i >= 0; i--) {
                boolean group = out.messages.get(i).peer_id instanceof TLRPC.TL_peerChat;
                if (group == req.users_only) {
                    out.messages.remove(i);
                }
            }
        }
        if (!out.messages.isEmpty()) {
            // The client pages global search by the last message's date and id.
            out.next_rate = out.messages.get(out.messages.size() - 1).date;
            out.flags |= 1;
        }
        return out;
    }

    private static TLObject searchCounters(TLRPC.TL_messages_getSearchCounters req) throws JamgramApi.ApiException {
        Vector<TLRPC.TL_messages_searchCounter> out = new Vector<>(TLRPC.TL_messages_searchCounter::TLdeserialize);
        boolean searchable = searchablePeer(req.peer);
        for (TLRPC.MessagesFilter f : req.filters) {
            TLRPC.TL_messages_searchCounter counter = new TLRPC.TL_messages_searchCounter();
            counter.filter = f;
            String filter = searchFilter(f);
            if (searchable && filter != null) {
                counter.count = runSearch(peerJson(req.peer), null, filter, 0, 1).count;
            }
            out.objects.add(counter);
        }
        return out;
    }

    private static TLObject updatePinnedMessage(TLRPC.TL_messages_updatePinnedMessage req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        body.addProperty("id", req.id);
        body.addProperty("unpin", req.unpin);
        return TlConverter.eventsUpdates(JamgramApi.post("/v1/messages/pin", body, true), selfId());
    }

    private static TLObject unpinAllMessages(TLRPC.TL_messages_unpinAllMessages req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        return affectedHistory(JamgramApi.post("/v1/messages/unpin-all", body, true));
    }

    private static TLObject readHistory(TLRPC.TL_messages_readHistory req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        body.addProperty("max_id", Math.max(1, req.max_id));
        JsonObject res = JamgramApi.post("/v1/messages/read", body, true);
        TLRPC.TL_messages_affectedMessages out = new TLRPC.TL_messages_affectedMessages();
        out.pts = res.get("pts").getAsInt();
        out.pts_count = res.get("advanced").getAsBoolean() ? 1 : 0;
        return out;
    }

    private static TLObject getDifference(TLRPC.TL_updates_getDifference req) throws JamgramApi.ApiException {
        return TlConverter.difference(JamgramApi.get("/v1/updates/difference?pts=" + Math.max(0, req.pts) + "&limit=200", true), selfId());
    }

    // ---- groups ----

    private static TLObject invited(JsonObject res) {
        TLRPC.TL_messages_invitedUsers out = new TLRPC.TL_messages_invitedUsers();
        out.updates = TlConverter.groupChangeUpdates(res, selfId());
        return out;
    }

    private static TLObject createChat(TLRPC.TL_messages_createChat req) throws JamgramApi.ApiException {
        JsonArray ids = new JsonArray();
        for (TLRPC.InputUser input : req.users) {
            ids.add(inputUserId(input));
        }
        JsonObject body = new JsonObject();
        body.addProperty("title", req.title);
        body.add("user_ids", ids);
        return invited(JamgramApi.post("/v1/groups", body, true));
    }

    private static TLObject addChatUser(TLRPC.TL_messages_addChatUser req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("user_id", inputUserId(req.user_id));
        return invited(JamgramApi.post("/v1/groups/" + req.chat_id + "/members", body, true));
    }

    private static TLObject deleteChatUser(TLRPC.TL_messages_deleteChatUser req) throws JamgramApi.ApiException {
        return TlConverter.groupChangeUpdates(JamgramApi.delete("/v1/groups/" + req.chat_id + "/members/" + inputUserId(req.user_id), true), selfId());
    }

    private static TLObject editChatTitle(TLRPC.TL_messages_editChatTitle req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("title", req.title);
        return TlConverter.groupChangeUpdates(JamgramApi.patch("/v1/groups/" + req.chat_id, body, true), selfId());
    }

    private static TLObject getFullChat(TLRPC.TL_messages_getFullChat req) throws JamgramApi.ApiException {
        JsonObject res = JamgramApi.get("/v1/groups/" + req.chat_id, true);
        TLRPC.Chat chat = TlConverter.chat(res.getAsJsonObject("chat"), selfId());

        TLRPC.TL_chatParticipants participants = new TLRPC.TL_chatParticipants();
        participants.chat_id = chat.id;
        participants.version = chat.version;
        long creatorId = res.getAsJsonObject("chat").get("creator_id").getAsLong();
        participants.admin_id = creatorId;
        for (JsonElement e : res.getAsJsonArray("members")) {
            JsonObject m = e.getAsJsonObject();
            long userId = m.get("user_id").getAsLong();
            TLRPC.ChatParticipant p = "creator".equals(m.get("role").getAsString()) ? new TLRPC.TL_chatParticipantCreator() : new TLRPC.TL_chatParticipant();
            p.user_id = userId;
            p.inviter_id = creatorId;
            p.date = m.get("joined_at").getAsInt();
            participants.participants.add(p);
        }
        TLRPC.TL_chatFull full = new TLRPC.TL_chatFull();
        full.id = chat.id;
        full.about = "";
        full.participants = participants;
        full.notify_settings = new TLRPC.TL_peerNotifySettings();
        full.available_reactions = new TLRPC.TL_chatReactionsAll();
        full.reactions_limit = 1;
        full.flags |= (1 << 18) | (1 << 20);

        TLRPC.TL_messages_chatFull out = new TLRPC.TL_messages_chatFull();
        out.full_chat = full;
        out.chats.add(chat);
        out.users.addAll(TlConverter.users(res.getAsJsonArray("users"), selfId()));
        return out;
    }

    private static TLObject getChats(TLRPC.TL_messages_getChats req) throws JamgramApi.ApiException {
        TLRPC.TL_messages_chats out = new TLRPC.TL_messages_chats();
        if (req.id.isEmpty()) {
            return out;
        }
        StringBuilder sb = new StringBuilder();
        for (long id : req.id) {
            sb.append(sb.length() == 0 ? "" : ",").append(id);
        }
        out.chats.addAll(TlConverter.chats(JamgramApi.get("/v1/chats?ids=" + sb, true).getAsJsonArray("chats"), selfId()));
        return out;
    }

    // ---- typing, presence, edit, delete, push ----

    private static TLObject updateStatus(TL_account.updateStatus req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("online", !req.offline);
        JamgramApi.post("/v1/presence", body, true);
        return new TLRPC.TL_boolTrue();
    }

    private static TLObject setTyping(TLRPC.TL_messages_setTyping req) throws JamgramApi.ApiException {
        String action = req.action instanceof TLRPC.TL_sendMessageTypingAction ? "typing"
                : req.action instanceof TLRPC.TL_sendMessageCancelAction ? "cancel" : null;
        if (action != null && (req.peer instanceof TLRPC.TL_inputPeerUser || req.peer instanceof TLRPC.TL_inputPeerChat)) {
            JsonObject body = new JsonObject();
            body.add("peer", peerJson(req.peer));
            body.addProperty("action", action);
            JamgramApi.post("/v1/typing", body, true);
        }
        return new TLRPC.TL_boolTrue();
    }

    private static TLObject editMessage(TLRPC.TL_messages_editMessage req) throws JamgramApi.ApiException {
        if (req.message == null) {
            throw new JamgramApi.ApiException(400, "MESSAGE_EMPTY", "only text edits are supported");
        }
        JsonObject body = new JsonObject();
        body.addProperty("text", req.message);
        JsonObject res = JamgramApi.patch("/v1/messages/" + req.id, body, true);
        return TlConverter.responseUpdates(res, "edit_message", selfId());
    }

    private static TLObject deleteMessages(TLRPC.TL_messages_deleteMessages req) throws JamgramApi.ApiException {
        JsonArray ids = new JsonArray();
        for (int id : req.id) {
            ids.add(id);
        }
        JsonObject body = new JsonObject();
        body.add("ids", ids);
        body.addProperty("revoke", req.revoke);
        JsonObject res = JamgramApi.post("/v1/messages/delete", body, true);
        TLRPC.TL_messages_affectedMessages out = new TLRPC.TL_messages_affectedMessages();
        out.pts = res.get("pts").getAsInt();
        out.pts_count = res.get("advanced").getAsBoolean() ? 1 : 0;
        return out;
    }

    private static TLObject registerDevice(TL_account.registerDevice req) throws JamgramApi.ApiException {
        if (req.token_type == 2 && req.token != null && !req.token.isEmpty()) { // 2 = Firebase Cloud Messaging
            JsonObject body = new JsonObject();
            body.addProperty("token", req.token);
            body.addProperty("platform", "fcm");
            JamgramApi.post("/v1/devices", body, true);
        }
        return new TLRPC.TL_boolTrue();
    }

    // ---- photos, videos and files ----

    private static final int PHOTO_MAX_CACHED_BYTES = 8 * 1024 * 1024;
    /** Upload parts wait on disk (by file id) until the message that uses the file arrives. */
    private static final java.util.Map<Long, java.util.concurrent.ConcurrentHashMap<Integer, Long>> UPLOAD_PARTS = new java.util.concurrent.ConcurrentHashMap<>();
    /** Files already stored on the server, so a retried send does not upload twice. */
    private static final java.util.Map<Long, JsonObject> UPLOADED = new java.util.concurrent.ConcurrentHashMap<>();
    private static final int DOWNLOAD_CACHE_BYTES = 24 * 1024 * 1024;
    private static final java.util.LinkedHashMap<String, byte[]> DOWNLOADS = new java.util.LinkedHashMap<>(16, 0.75f, true);
    private static int downloadBytes;

    private static java.io.File partFile(long fileId, int part) {
        java.io.File dir = new java.io.File(org.telegram.messenger.ApplicationLoader.applicationContext.getCacheDir(), "jamgram_uploads");
        //noinspection ResultOfMethodCallIgnored
        dir.mkdirs();
        return new java.io.File(dir, fileId + "." + part);
    }

    /** Copies the part now: the client frees the native buffer as soon as the request is dispatched. */
    private static Call keepUploadPart(long fileId, int part, org.telegram.tgnet.NativeByteBuffer buffer) {
        byte[] data = new byte[buffer.limit()];
        buffer.rewind();
        buffer.readBytes(data, false);
        buffer.reuse();
        return () -> {
            try (java.io.FileOutputStream out = new java.io.FileOutputStream(partFile(fileId, part))) {
                out.write(data);
            } catch (java.io.IOException e) {
                throw new JamgramApi.ApiException(500, "UPLOAD_FAILED", String.valueOf(e.getMessage()));
            }
            UPLOAD_PARTS.computeIfAbsent(fileId, k -> new java.util.concurrent.ConcurrentHashMap<>()).put(part, (long) data.length);
            return new TLRPC.TL_boolTrue();
        };
    }

    /** The buffered parts of an uploaded file, in order, as one request body that can be replayed. */
    private static okhttp3.RequestBody uploadBody(TLRPC.InputFile file, java.util.List<java.io.File> filesOut) throws JamgramApi.ApiException {
        java.util.Map<Integer, Long> parts = UPLOAD_PARTS.get(file.id);
        if (parts == null || parts.size() < file.parts) {
            throw new JamgramApi.ApiException(400, "FILE_PARTS_INVALID", "upload incomplete");
        }
        long total = 0;
        for (int i = 0; i < file.parts; i++) {
            Long size = parts.get(i);
            if (size == null) {
                throw new JamgramApi.ApiException(400, "FILE_PART_MISSING", "missing part " + i);
            }
            filesOut.add(partFile(file.id, i));
            total += size;
        }
        final long length = total;
        final java.util.List<java.io.File> files = filesOut;
        return new okhttp3.RequestBody() {
            @Override
            public okhttp3.MediaType contentType() {
                return okhttp3.MediaType.get("application/octet-stream");
            }

            @Override
            public long contentLength() {
                return length;
            }

            @Override
            public void writeTo(okio.BufferedSink sink) throws java.io.IOException {
                for (java.io.File f : files) {
                    try (okio.Source source = okio.Okio.source(f)) {
                        sink.writeAll(source);
                    }
                }
            }
        };
    }

    private static void forgetUpload(TLRPC.InputFile file) {
        UPLOAD_PARTS.remove(file.id);
        for (int i = 0; i < file.parts; i++) {
            //noinspection ResultOfMethodCallIgnored
            partFile(file.id, i).delete();
        }
    }

    /** Stores an uploaded file on the server and returns its media info; repeats of the same upload reuse the first result. */
    private static JsonObject storeUpload(TLRPC.InputFile file, String path, boolean cachePhoto) throws JamgramApi.ApiException {
        JsonObject done = UPLOADED.get(file.id);
        if (done != null) {
            return done;
        }
        java.util.List<java.io.File> files = new java.util.ArrayList<>();
        okhttp3.RequestBody body = uploadBody(file, files);
        JsonObject info = JamgramApi.postBody(path, body);
        UPLOADED.put(file.id, info);
        long total = 0;
        for (java.io.File f : files) {
            total += f.length();
        }
        if (cachePhoto && total <= PHOTO_MAX_CACHED_BYTES) {
            try (java.io.ByteArrayOutputStream all = new java.io.ByteArrayOutputStream()) {
                for (java.io.File f : files) {
                    all.write(java.nio.file.Files.readAllBytes(f.toPath()));
                }
                cacheDownload("p" + info.get("id").getAsLong(), all.toByteArray());
            } catch (java.io.IOException ignored) {
                // the photo is fetched from the server on first view instead
            }
        }
        forgetUpload(file);
        return info;
    }

    private static JsonObject storeUploadedPhoto(TLRPC.InputFile file) throws JamgramApi.ApiException {
        return storeUpload(file, "/v1/media/photos", true);
    }

    private static JsonObject storeUploadedDocument(TLRPC.TL_inputMediaUploadedDocument media) throws JamgramApi.ApiException {
        JsonObject known = UPLOADED.get(media.file.id);
        if (known != null) {
            return known;
        }
        boolean video = false;
        boolean round = false;
        TLRPC.DocumentAttribute audio = null;
        String name = null;
        double duration = 0;
        int w = 0;
        int h = 0;
        for (TLRPC.DocumentAttribute attr : media.attributes) {
            if (attr instanceof TLRPC.TL_documentAttributeVideo && !media.force_file) {
                video = true;
                round = attr.round_message;
                duration = attr.duration;
                w = attr.w;
                h = attr.h;
            } else if (attr instanceof TLRPC.TL_documentAttributeAudio && !media.force_file) {
                audio = attr;
                duration = attr.duration;
            } else if (attr instanceof TLRPC.TL_documentAttributeFilename) {
                name = attr.file_name;
            }
        }
        if (video && (media.mime_type == null || !media.mime_type.startsWith("video/"))) {
            video = false;
        }
        if (video) {
            audio = null;
        }
        String kind = video ? "video" : audio != null ? "audio" : "document";
        StringBuilder path = new StringBuilder("/v1/media/files?kind=").append(kind);
        if (audio != null) {
            path.append("&duration=").append((int) Math.round(duration));
            if (audio.voice) {
                path.append("&voice=1");
                if (audio.waveform != null && audio.waveform.length > 0) {
                    path.append("&waveform=").append(java.net.URLEncoder.encode(android.util.Base64.encodeToString(audio.waveform, android.util.Base64.NO_WRAP)));
                }
            } else {
                if (audio.title != null) {
                    path.append("&title=").append(java.net.URLEncoder.encode(audio.title));
                }
                if (audio.performer != null) {
                    path.append("&performer=").append(java.net.URLEncoder.encode(audio.performer));
                }
            }
        }
        if (round) {
            path.append("&round=1");
        }
        path.append("&mime=").append(java.net.URLEncoder.encode(media.mime_type == null ? "application/octet-stream" : media.mime_type));
        if (name != null) {
            path.append("&name=").append(java.net.URLEncoder.encode(name));
        }
        if (video) {
            path.append("&duration=").append((int) Math.round(duration)).append("&w=").append(w).append("&h=").append(h);
            if (media.thumb != null) {
                try {
                    path.append("&thumb_id=").append(storeUploadedPhoto(media.thumb).get("id").getAsLong());
                } catch (JamgramApi.ApiException e) {
                    if (e.status == -1) {
                        throw e;
                    }
                    // a preview that cannot be stored must not stop the video from being sent
                }
            }
        }
        return storeUpload(media.file, path.toString(), false);
    }

    /** Resolves an input media to the media info the server stored (uploading it first when it is new). */
    private static JsonObject mediaFor(TLRPC.InputMedia media) throws JamgramApi.ApiException {
        if (media instanceof TLRPC.TL_inputMediaUploadedPhoto) {
            return storeUploadedPhoto(((TLRPC.TL_inputMediaUploadedPhoto) media).file);
        } else if (media instanceof TLRPC.TL_inputMediaUploadedDocument) {
            return storeUploadedDocument((TLRPC.TL_inputMediaUploadedDocument) media);
        }
        long id;
        if (media instanceof TLRPC.TL_inputMediaPhoto) {
            id = ((TLRPC.TL_inputMediaPhoto) media).id.id;
        } else if (media instanceof TLRPC.TL_inputMediaDocument) {
            id = ((TLRPC.TL_inputMediaDocument) media).id.id;
        } else {
            throw new JamgramApi.ApiException(400, "MEDIA_INVALID", "only photos, videos and files are supported");
        }
        JsonObject info = new JsonObject();
        info.addProperty("id", id);
        return info;
    }

    private static TLObject uploadMedia(TLRPC.TL_messages_uploadMedia req) throws JamgramApi.ApiException {
        return TlConverter.mediaFromJson(mediaFor(req.media), (int) (System.currentTimeMillis() / 1000));
    }

    /** Posts one media message and returns the server's response. */
    private static JsonObject postMedia(TLRPC.InputPeer peer, long mediaId, String caption, long randomId, TLRPC.InputReplyTo replyTo) throws JamgramApi.ApiException {
        JsonObject media = new JsonObject();
        media.addProperty("photo_id", mediaId);
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(peer));
        body.addProperty("text", caption == null ? "" : caption);
        body.addProperty("random_id", randomId);
        body.add("media", media);
        addReplyTo(body, replyTo);
        return JamgramApi.post("/v1/messages", body, true);
    }

    private static void addSent(TLRPC.TL_updates out, JsonObject res, long randomId) {
        JsonObject msg = res.getAsJsonObject("message");
        org.telegram.tgnet.tl.TL_update.TL_updateMessageID idUpdate = new org.telegram.tgnet.tl.TL_update.TL_updateMessageID();
        idUpdate.id = msg.get("id").getAsInt();
        idUpdate.random_id = randomId;
        out.updates.add(idUpdate);
        org.telegram.tgnet.tl.TL_update.TL_updateNewMessage newMessage = new org.telegram.tgnet.tl.TL_update.TL_updateNewMessage();
        newMessage.message = TlConverter.message(msg, selfId(), false);
        newMessage.pts = res.get("pts").getAsInt();
        newMessage.pts_count = 1;
        out.updates.add(newMessage);
        if (res.has("users")) {
            for (TLRPC.User u : TlConverter.users(res.getAsJsonArray("users"), selfId())) {
                if (!containsUser(out.users, u.id)) {
                    out.users.add(u);
                }
            }
        }
        if (res.has("chats")) {
            out.chats.addAll(TlConverter.chats(res.getAsJsonArray("chats"), selfId()));
        }
    }

    private static TLObject sendMedia(TLRPC.TL_messages_sendMedia req) throws JamgramApi.ApiException {
        if (req.media instanceof TLRPC.TL_inputMediaWebPage) {
            return sendWithPreview(req);
        }
        long mediaId = mediaFor(req.media).get("id").getAsLong();
        JsonObject res = postMedia(req.peer, mediaId, req.message, req.random_id, req.reply_to);
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        out.date = (int) (System.currentTimeMillis() / 1000);
        addSent(out, res, req.random_id);
        return out;
    }

    /** A text message with a link preview: the server attaches the preview it has (or fetches) for the URL. */
    private static TLObject sendWithPreview(TLRPC.TL_messages_sendMedia req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.add("peer", peerJson(req.peer));
        body.addProperty("text", req.message == null ? "" : req.message);
        body.addProperty("random_id", req.random_id);
        body.addProperty("webpage_url", ((TLRPC.TL_inputMediaWebPage) req.media).url);
        addReplyTo(body, req.reply_to);
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        out.date = (int) (System.currentTimeMillis() / 1000);
        addSent(out, JamgramApi.post("/v1/messages", body, true), req.random_id);
        return out;
    }

    private static final java.util.regex.Pattern URL_PATTERN = java.util.regex.Pattern.compile(
            "(?i)\\b((?:https?://)?(?:[a-z0-9-]+\\.)+[a-z]{2,}(?::\\d+)?(?:/[^\\s]*)?)");

    /** The first link in a draft, as the client marks it with entities or as plain text. */
    private static String firstLink(String text, ArrayList<TLRPC.MessageEntity> entities) {
        if (text == null) {
            return null;
        }
        if (entities != null) {
            for (TLRPC.MessageEntity e : entities) {
                if (e instanceof TLRPC.TL_messageEntityTextUrl && e.url != null) {
                    return e.url;
                }
                if (e instanceof TLRPC.TL_messageEntityUrl && e.offset >= 0 && e.offset + e.length <= text.length()) {
                    return text.substring(e.offset, e.offset + e.length);
                }
            }
        }
        java.util.regex.Matcher m = URL_PATTERN.matcher(text);
        return m.find() ? m.group(1) : null;
    }

    private static TLObject getWebPagePreview(TL_account.getWebPagePreview req) throws JamgramApi.ApiException {
        TL_account.webPagePreview out = new TL_account.webPagePreview();
        out.media = new TLRPC.TL_messageMediaEmpty();
        String link = firstLink(req.message, req.entities);
        if (link == null) {
            return out;
        }
        try {
            JsonObject res = JamgramApi.get("/v1/link-preview?url=" + android.net.Uri.encode(link), true);
            out.media = TlConverter.webPageMedia(res.getAsJsonObject("webpage"), (int) (System.currentTimeMillis() / 1000));
        } catch (JamgramApi.ApiException e) {
            if (e.status != 404) {
                throw e;
            }
        }
        return out;
    }

    /** Albums are sent as separate messages; the server has no grouped media. */
    private static TLObject sendMultiMedia(TLRPC.TL_messages_sendMultiMedia req) throws JamgramApi.ApiException {
        TLRPC.TL_updates out = new TLRPC.TL_updates();
        out.date = (int) (System.currentTimeMillis() / 1000);
        for (TLRPC.TL_inputSingleMedia item : req.multi_media) {
            long mediaId = mediaFor(item.media).get("id").getAsLong();
            addSent(out, postMedia(req.peer, mediaId, item.message, item.random_id, req.reply_to), item.random_id);
        }
        return out;
    }


    // ---- calls ----

    private static TLObject getDhConfig() throws JamgramApi.ApiException {
        JsonObject res = JamgramApi.get("/v1/calls/config", true);
        TLRPC.TL_messages_dhConfig out = new TLRPC.TL_messages_dhConfig();
        out.g = res.get("g").getAsInt();
        out.p = android.util.Base64.decode(res.get("p").getAsString(), android.util.Base64.DEFAULT);
        out.version = res.get("version").getAsInt();
        out.random = android.util.Base64.decode(res.get("random").getAsString(), android.util.Base64.DEFAULT);
        return out;
    }

    private static String b64(byte[] data) {
        return android.util.Base64.encodeToString(data, android.util.Base64.NO_WRAP);
    }

    private static JsonObject protocolJson(TL_phone.TL_phoneCallProtocol p) {
        JsonObject j = new JsonObject();
        j.addProperty("udp_p2p", p.udp_p2p);
        j.addProperty("udp_reflector", p.udp_reflector);
        j.addProperty("min_layer", p.min_layer);
        j.addProperty("max_layer", p.max_layer);
        JsonArray versions = new JsonArray();
        for (String v : p.library_versions) {
            versions.add(v);
        }
        j.add("library_versions", versions);
        return j;
    }

    /** The reply to a call request: the call as this user sees it plus the other party, whom the client must know. */
    private static TLObject phoneCallReply(JsonObject res) throws JamgramApi.ApiException {
        JsonObject call = res.getAsJsonObject("call");
        TL_phone.TL_phone_phoneCall out = new TL_phone.TL_phone_phoneCall();
        out.phone_call = TlConverter.phoneCall(call, selfId());
        Set<Long> ids = new HashSet<>();
        ids.add(call.get("caller_id").getAsLong() == selfId() ? call.get("callee_id").getAsLong() : call.get("caller_id").getAsLong());
        out.users.addAll(fetchUsers(ids));
        return out;
    }

    private static TLObject requestCall(TL_phone.requestCall req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("user_id", inputUserId(req.user_id));
        body.addProperty("g_a_hash", b64(req.g_a_hash));
        body.addProperty("video", req.video);
        body.add("protocol", protocolJson(req.protocol));
        JsonObject res = JamgramApi.post("/v1/calls", body, true);
        JsonObject call = res.getAsJsonObject("call");
        if ("discarded".equals(call.get("state").getAsString())) {
            // Busy: the client expects a waiting call first, and then learns from an update that it ended.
            JsonObject waiting = call.deepCopy();
            waiting.addProperty("state", "requested");
            JsonObject waitingRes = new JsonObject();
            waitingRes.add("call", waiting);
            TLObject reply = phoneCallReply(waitingRes);
            TLRPC.TL_updates updates = new TLRPC.TL_updates();
            TL_update.TL_updatePhoneCall u = new TL_update.TL_updatePhoneCall();
            u.phone_call = TlConverter.phoneCall(call, selfId());
            updates.updates.add(u);
            updates.date = (int) (System.currentTimeMillis() / 1000);
            Utilities.stageQueue.postRunnable(() -> org.telegram.messenger.AccountInstance.getInstance(org.telegram.messenger.UserConfig.selectedAccount)
                    .getMessagesController().processUpdates(updates, false), 700);
            return reply;
        }
        return phoneCallReply(res);
    }

    private interface Reply {
        TLObject make() throws JamgramApi.ApiException;
    }

    private static TLObject callAction(String action, long callId, JsonObject body, Reply reply) throws JamgramApi.ApiException {
        JamgramApi.post("/v1/calls/" + callId + action, body, true);
        return reply.make();
    }

    private static TLObject acceptCall(TL_phone.acceptCall req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("g_b", b64(req.g_b));
        body.add("protocol", protocolJson(req.protocol));
        return phoneCallReply(JamgramApi.post("/v1/calls/" + req.peer.id + "/accept", body, true));
    }

    private static TLObject confirmCall(TL_phone.confirmCall req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("g_a", b64(req.g_a));
        body.addProperty("key_fingerprint", req.key_fingerprint);
        body.add("protocol", protocolJson(req.protocol));
        return phoneCallReply(JamgramApi.post("/v1/calls/" + req.peer.id + "/confirm", body, true));
    }

    private static TLObject discardCall(TL_phone.discardCall req) throws JamgramApi.ApiException {
        String reason = req.reason instanceof TLRPC.TL_phoneCallDiscardReasonMissed ? "missed"
                : req.reason instanceof TLRPC.TL_phoneCallDiscardReasonBusy ? "busy"
                : req.reason instanceof TLRPC.TL_phoneCallDiscardReasonDisconnect ? "disconnect" : "hangup";
        JsonObject body = new JsonObject();
        body.addProperty("reason", reason);
        body.addProperty("duration", req.duration);
        JamgramApi.post("/v1/calls/" + req.peer.id + "/discard", body, true);
        return new TLRPC.TL_updates();
    }

    private static TLObject sendSignalingData(TL_phone.sendSignalingData req) throws JamgramApi.ApiException {
        JsonObject body = new JsonObject();
        body.addProperty("data", b64(req.data));
        JamgramApi.post("/v1/calls/" + req.peer.id + "/signal", body, true);
        return new TLRPC.TL_boolTrue();
    }

    // ---- reactions ----

    private static TLObject availableReactions(TLRPC.TL_messages_getAvailableReactions req) {
        if (req.hash == ReactionCatalog.HASH) {
            return new TLRPC.TL_messages_availableReactionsNotModified();
        }
        return ReactionCatalog.available();
    }

    private static TLObject sendReaction(TLRPC.TL_messages_sendReaction req) throws JamgramApi.ApiException {
        String emoji = null;
        for (TLRPC.Reaction r : req.reaction) {
            if (r instanceof TLRPC.TL_reactionEmoji) {
                emoji = ((TLRPC.TL_reactionEmoji) r).emoticon; // the server keeps one reaction per person: the newest
            }
        }
        String path = "/v1/messages/" + req.msg_id + "/reaction";
        JsonObject res;
        if (emoji == null) {
            res = JamgramApi.delete(path, true);
        } else {
            JsonObject body = new JsonObject();
            body.addProperty("emoji", emoji);
            res = JamgramApi.put(path, body, true);
        }
        if (res.has("unchanged")) {
            return new TLRPC.TL_updates();
        }
        return TlConverter.responseUpdates(res, "message_reactions", selfId());
    }

    // ---- profile and group photos ----

    private static TLRPC.TL_photos_photo profilePhotoResult(JsonObject me) {
        TLRPC.User user = TlConverter.user(me, selfId());
        TLRPC.TL_photos_photo out = new TLRPC.TL_photos_photo();
        out.photo = me.has("avatar_id")
                ? TlConverter.photoMedia(me.get("avatar_id").getAsLong(), 640, 640, 0, (int) (System.currentTimeMillis() / 1000)).photo
                : new TLRPC.TL_photoEmpty();
        out.users.add(user);
        return out;
    }

    private static TLObject uploadProfilePhoto(TLRPC.TL_photos_uploadProfilePhoto req) throws JamgramApi.ApiException {
        if (req.file == null) {
            throw new JamgramApi.ApiException(400, "PHOTO_INVALID", "only photos are supported");
        }
        JsonObject body = new JsonObject();
        body.addProperty("photo_id", storeUploadedPhoto(req.file).get("id").getAsLong());
        return profilePhotoResult(JamgramApi.put("/v1/me/avatar", body, true));
    }

    private static TLObject removeProfilePhoto() throws JamgramApi.ApiException {
        return profilePhotoResult(JamgramApi.delete("/v1/me/avatar", true));
    }

    private static TLObject getUserPhotos(TLRPC.TL_photos_getUserPhotos req) throws JamgramApi.ApiException {
        TLRPC.TL_photos_photos out = new TLRPC.TL_photos_photos();
        long id = inputUserId(req.user_id);
        Set<Long> ids = new HashSet<>();
        ids.add(id);
        for (TLRPC.User u : fetchUsers(ids)) {
            out.users.add(u);
            if (u.photo instanceof TLRPC.TL_userProfilePhoto && req.offset == 0) {
                out.photos.add(TlConverter.photoMedia(u.photo.photo_id, 640, 640, 0, (int) (System.currentTimeMillis() / 1000)).photo);
            }
        }
        return out;
    }

    private static TLObject editChatPhoto(TLRPC.TL_messages_editChatPhoto req) throws JamgramApi.ApiException {
        String path = "/v1/groups/" + req.chat_id + "/avatar";
        JsonObject res;
        if (req.photo instanceof TLRPC.TL_inputChatUploadedPhoto && ((TLRPC.TL_inputChatUploadedPhoto) req.photo).file != null) {
            JsonObject body = new JsonObject();
            body.addProperty("photo_id", storeUploadedPhoto(((TLRPC.TL_inputChatUploadedPhoto) req.photo).file).get("id").getAsLong());
            res = JamgramApi.put(path, body, true);
        } else if (req.photo instanceof TLRPC.TL_inputChatPhotoEmpty) {
            res = JamgramApi.delete(path, true);
        } else {
            throw new JamgramApi.ApiException(400, "PHOTO_INVALID", "only uploaded photos are supported");
        }
        return TlConverter.groupChangeUpdates(res, selfId());
    }

    private static void cacheDownload(String key, byte[] data) {
        synchronized (DOWNLOADS) {
            byte[] previous = DOWNLOADS.put(key, data);
            if (previous != null) {
                downloadBytes -= previous.length;
            }
            downloadBytes += data.length;
            java.util.Iterator<java.util.Map.Entry<String, byte[]>> it = DOWNLOADS.entrySet().iterator();
            while (downloadBytes > DOWNLOAD_CACHE_BYTES && it.hasNext()) {
                java.util.Map.Entry<String, byte[]> eldest = it.next();
                if (eldest.getKey().equals(key)) {
                    break;
                }
                downloadBytes -= eldest.getValue().length;
                it.remove();
            }
        }
    }

    /** Small whole files (photos, previews) are fetched once and served from memory in chunks. */
    private static byte[] downloadWhole(String cacheKey, String path) throws JamgramApi.ApiException {
        synchronized (DOWNLOADS) {
            byte[] hit = DOWNLOADS.get(cacheKey);
            if (hit != null) {
                return hit;
            }
        }
        byte[] data = JamgramApi.getBytes(path);
        cacheDownload(cacheKey, data);
        return data;
    }

    private static TLObject fileResult(byte[] data, int offset, int length) throws JamgramApi.ApiException {
        try {
            org.telegram.tgnet.NativeByteBuffer buffer = new org.telegram.tgnet.NativeByteBuffer(length);
            buffer.writeBytes(data, offset, length);
            buffer.rewind();
            TLRPC.TL_upload_file out = new TLRPC.TL_upload_file();
            out.type = new TLRPC.TL_storage_fileJpeg();
            out.mtime = (int) (System.currentTimeMillis() / 1000);
            out.bytes = buffer;
            return out;
        } catch (Exception e) {
            throw new JamgramApi.ApiException(500, "internal", String.valueOf(e.getMessage()));
        }
    }

    private static TLObject getFile(TLRPC.TL_upload_getFile req) throws JamgramApi.ApiException {
        if (req.location instanceof TLRPC.TL_inputDocumentFileLocation && MockChats.isMockMedia(req.location.id)) {
            return mockFile(req.location.id, req.location.thumb_size != null && !req.location.thumb_size.isEmpty(), req.offset, req.limit);
        } else if (req.location instanceof TLRPC.TL_inputPhotoFileLocation && MockChats.isMockMedia(req.location.id)) {
            return mockFile(req.location.id, false, req.offset, req.limit);
        } else if (req.location instanceof TLRPC.TL_inputPeerPhotoFileLocation && MockChats.isMockMedia(((TLRPC.TL_inputPeerPhotoFileLocation) req.location).photo_id)) {
            return mockFile(((TLRPC.TL_inputPeerPhotoFileLocation) req.location).photo_id, false, req.offset, req.limit);
        }
        byte[] data;
        int offset = 0;
        if (req.location instanceof TLRPC.TL_inputDocumentFileLocation && ReactionCatalog.isIcon(req.location.id)) {
            data = ReactionCatalog.png(req.location.id);
            offset = (int) Math.min(req.offset, data.length);
        } else if (req.location instanceof TLRPC.TL_inputDocumentFileLocation) {
            long id = req.location.id;
            String thumb = req.location.thumb_size;
            if (thumb != null && !thumb.isEmpty()) {
                data = downloadWhole("t" + id, "/v1/media/" + id + "/thumb");
                offset = (int) Math.min(req.offset, data.length);
            } else {
                // Videos and files can be large: fetch only the requested range.
                data = JamgramApi.getRange("/v1/media/" + id, req.offset, req.limit);
            }
        } else if (req.location instanceof TLRPC.TL_inputPhotoFileLocation) {
            long id = req.location.id;
            data = downloadWhole("p" + id, "/v1/media/" + id);
            offset = (int) Math.min(req.offset, data.length);
        } else if (req.location instanceof TLRPC.TL_inputPeerPhotoFileLocation) {
            long id = ((TLRPC.TL_inputPeerPhotoFileLocation) req.location).photo_id;
            data = downloadWhole("p" + id, "/v1/media/" + id);
            offset = (int) Math.min(req.offset, data.length);
        } else {
            throw new JamgramApi.ApiException(400, "LOCATION_INVALID", "unsupported download");
        }
        return fileResult(data, offset, Math.max(0, Math.min(req.limit, data.length - offset)));
    }
}
