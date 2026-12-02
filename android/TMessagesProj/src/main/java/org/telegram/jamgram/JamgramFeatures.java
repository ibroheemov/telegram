package org.telegram.jamgram;

/**
 * What the Jamgram server supports. Telegram screens that would send requests for anything else
 * are hidden behind these flags, so users never reach a control that cannot work.
 */
public final class JamgramFeatures {

    public static final boolean CALLS = false; // call log and the tab long-press menus
    public static final boolean VOICE_CALLS = true;
    public static final boolean MESSAGE_SEARCH = true;
    public static final boolean REPORTING = false;
    public static final boolean CLEAR_OR_DELETE_CHAT = true;
    public static final boolean WALLPAPERS = false;
    public static final boolean CHANNELS = false;
    public static final boolean STORIES = false;
    public static final boolean FORWARD_AND_REPLY = true;
    public static final boolean ATTACHMENTS = true; // the attach sheet offers Gallery, Camera, File and Music
    public static final boolean PROFILE_PHOTOS = true;
    public static final boolean VOICE_MESSAGES = true;
    public static final boolean STICKERS_AND_GIFS = false;
    public static final boolean PREMIUM_AND_PAYMENTS = false;
    public static final boolean MULTI_ACCOUNT = false;
    public static final boolean SERVER_SETTINGS = false;
    public static final boolean HELP_LINKS = false;
    public static final boolean ADD_CONTACT_BY_PHONE = false;
    public static final boolean QR_CODE = false;

    private JamgramFeatures() {
    }
}
