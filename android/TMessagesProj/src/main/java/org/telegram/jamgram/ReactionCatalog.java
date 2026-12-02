package org.telegram.jamgram;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Paint;

import org.telegram.tgnet.TLRPC;

import java.io.ByteArrayOutputStream;
import java.util.concurrent.ConcurrentHashMap;

/**
 * The reactions the server accepts, presented to the client as Telegram would: each one is an "available
 * reaction" whose icons are documents. The icons are the emoji drawn to a PNG on the device, so there is
 * nothing to download and no sticker set involved.
 */
final class ReactionCatalog {

    static final int HASH = 1;
    private static final long ICON_BASE = 9_000_000_000_000L;
    private static final int ICON_SIZE = 128;
    // Must match store.AllowedReactions on the server.
    private static final String[] EMOJI = {"\uD83D\uDC4D", "\uD83D\uDC4E", "\u2764", "\uD83D\uDD25", "\uD83D\uDE01", "\uD83D\uDE22", "\uD83C\uDF89", "\uD83E\uDD14"};
    private static final String[] TITLES = {"Thumbs Up", "Thumbs Down", "Love", "Fire", "Laugh", "Cry", "Celebrate", "Thinking"};
    private static final ConcurrentHashMap<Integer, byte[]> PNGS = new ConcurrentHashMap<>();

    private ReactionCatalog() {
    }

    static boolean isIcon(long documentId) {
        return documentId > ICON_BASE && documentId <= ICON_BASE + EMOJI.length;
    }

    static byte[] png(long documentId) {
        int index = (int) (documentId - ICON_BASE - 1);
        return PNGS.computeIfAbsent(index, i -> {
            Bitmap bitmap = Bitmap.createBitmap(ICON_SIZE, ICON_SIZE, Bitmap.Config.ARGB_8888);
            Canvas canvas = new Canvas(bitmap);
            Paint paint = new Paint(Paint.ANTI_ALIAS_FLAG);
            paint.setTextSize(ICON_SIZE * 0.78f);
            paint.setTextAlign(Paint.Align.CENTER);
            Paint.FontMetrics fm = paint.getFontMetrics();
            canvas.drawText(EMOJI[i], ICON_SIZE / 2f, ICON_SIZE / 2f - (fm.ascent + fm.descent) / 2f, paint);
            ByteArrayOutputStream out = new ByteArrayOutputStream();
            bitmap.compress(Bitmap.CompressFormat.PNG, 100, out);
            bitmap.recycle();
            return out.toByteArray();
        });
    }

    private static TLRPC.Document icon(int index) {
        TLRPC.TL_document doc = new TLRPC.TL_document();
        doc.id = ICON_BASE + index + 1;
        doc.access_hash = 1;
        doc.file_reference = new byte[0];
        doc.date = 1;
        doc.mime_type = "image/png";
        doc.size = png(doc.id).length;
        doc.dc_id = 1;
        TLRPC.TL_documentAttributeImageSize size = new TLRPC.TL_documentAttributeImageSize();
        size.w = ICON_SIZE;
        size.h = ICON_SIZE;
        doc.attributes.add(size);
        return doc;
    }

    static TLRPC.TL_messages_availableReactions available() {
        TLRPC.TL_messages_availableReactions out = new TLRPC.TL_messages_availableReactions();
        out.hash = HASH;
        for (int i = 0; i < EMOJI.length; i++) {
            TLRPC.TL_availableReaction r = new TLRPC.TL_availableReaction();
            r.reaction = EMOJI[i];
            r.title = TITLES[i];
            r.static_icon = icon(i);
            r.appear_animation = icon(i);
            r.select_animation = icon(i);
            r.activate_animation = icon(i);
            r.effect_animation = icon(i);
            r.around_animation = icon(i);
            r.center_icon = icon(i);
            r.flags |= 2;
            out.reactions.add(r);
        }
        return out;
    }
}
