package org.telegram.jamgram;

import android.app.Activity;
import android.app.DatePickerDialog;
import android.app.TimePickerDialog;
import android.content.Context;
import android.content.Intent;
import android.content.res.ColorStateList;
import android.database.Cursor;
import android.graphics.Bitmap;
import android.graphics.BitmapFactory;
import android.graphics.Outline;
import android.net.Uri;
import android.os.Bundle;
import android.provider.OpenableColumns;
import android.text.InputType;
import android.text.TextUtils;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.ViewOutlineProvider;
import android.widget.Button;
import android.widget.CheckBox;
import android.widget.EditText;
import android.widget.ImageView;
import android.widget.LinearLayout;
import android.widget.RadioButton;
import android.widget.RadioGroup;
import android.widget.ScrollView;
import android.widget.TextView;
import android.widget.Toast;

import com.google.gson.JsonObject;

import org.telegram.messenger.AndroidUtilities;
import org.telegram.messenger.FileLog;
import org.telegram.messenger.MessagesController;
import org.telegram.messenger.R;
import org.telegram.messenger.Utilities;
import org.telegram.ui.ActionBar.ActionBar;
import org.telegram.ui.ActionBar.AlertDialog;
import org.telegram.ui.ActionBar.BaseFragment;
import org.telegram.ui.ActionBar.Theme;
import org.telegram.ui.ChatActivity;

import java.io.File;
import java.io.FileOutputStream;
import java.io.InputStream;
import java.io.OutputStream;
import java.text.SimpleDateFormat;
import java.util.ArrayList;
import java.util.Calendar;
import java.util.Collections;
import java.util.Comparator;
import java.util.Date;
import java.util.HashSet;
import java.util.Locale;
import java.util.Set;

import static org.telegram.messenger.LocaleController.formatString;
import static org.telegram.messenger.LocaleController.getString;

/**
 * Builds a mock chat: who the other person is (name, photo, online status) and every entry with its side, date and
 * time: messages with text, attachments, reactions, pins and read ticks, and call entries. Mock chats stay on this
 * device (see {@link MockChats}).
 */
public class MockChatEditorActivity extends BaseFragment {

    private static final int DONE = 1;
    private static final int PICK_ATTACHMENT = 7301;
    private static final int PICK_AVATAR = 7302;

    private MockChats.Chat draft;
    private int openMessageId;
    private boolean saved;
    /** Files stored while editing; those the saved chat does not use are removed when the editor closes. */
    private final Set<Long> draftFiles = new HashSet<>();

    private EditText firstName;
    private EditText lastName;
    private CheckBox online;
    private ImageView avatarView;
    private Button avatarButton;
    private Button removeAvatarButton;
    private LinearLayout messageList;
    /** Receives the file picked for the open message form. */
    private Utilities.Callback<JsonObject> attachmentTarget;

    /** userId 0 starts a new mock chat; messageId opens that entry's form right away. */
    public static MockChatEditorActivity of(long userId, int messageId) {
        Bundle args = new Bundle();
        args.putLong("user_id", userId);
        args.putInt("message_id", messageId);
        return new MockChatEditorActivity(args);
    }

    public static MockChatEditorActivity of(long userId) {
        return of(userId, 0);
    }

    public MockChatEditorActivity(Bundle args) {
        super(args);
    }

    @Override
    public boolean onFragmentCreate() {
        long userId = getArguments() == null ? 0 : getArguments().getLong("user_id");
        openMessageId = getArguments() == null ? 0 : getArguments().getInt("message_id");
        draft = userId != 0 ? MockChats.get(userId) : null;
        if (draft == null) {
            draft = new MockChats.Chat();
        }
        return super.onFragmentCreate();
    }

    @Override
    public void onFragmentDestroy() {
        super.onFragmentDestroy();
        if (!draftFiles.isEmpty()) {
            Set<Long> files = new HashSet<>(draftFiles);
            Utilities.globalQueue.postRunnable(() -> MockChats.discardUnused(files));
        }
    }

    private int color(int key) {
        return Theme.getColor(key, getResourceProvider());
    }

    @Override
    public View createView(Context context) {
        actionBar.setBackButtonImage(R.drawable.ic_ab_back);
        actionBar.setAllowOverlayTitle(true);
        actionBar.setTitle(getString(draft.userId == 0 ? R.string.JamgramMockNew : R.string.JamgramMockEdit));
        actionBar.setActionBarMenuOnItemClick(new ActionBar.ActionBarMenuOnItemClick() {
            @Override
            public void onItemClick(int id) {
                if (id == -1) {
                    finishFragment();
                } else if (id == DONE) {
                    save();
                }
            }
        });
        actionBar.createMenu().addItem(DONE, R.drawable.ic_ab_done);

        ScrollView scroll = new ScrollView(context);
        scroll.setBackgroundColor(color(Theme.key_windowBackgroundGray));
        LinearLayout root = new LinearLayout(context);
        root.setOrientation(LinearLayout.VERTICAL);
        scroll.addView(root, new ScrollView.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        root.addView(note(context, getString(R.string.JamgramMockInfo)));

        LinearLayout person = section(context, root, getString(R.string.JamgramMockPerson));
        LinearLayout photoRow = new LinearLayout(context);
        photoRow.setOrientation(LinearLayout.HORIZONTAL);
        photoRow.setGravity(Gravity.CENTER_VERTICAL);
        avatarView = new ImageView(context);
        avatarView.setScaleType(ImageView.ScaleType.CENTER_CROP);
        avatarView.setClipToOutline(true);
        avatarView.setOutlineProvider(new ViewOutlineProvider() {
            @Override
            public void getOutline(View view, Outline outline) {
                outline.setOval(0, 0, view.getWidth(), view.getHeight());
            }
        });
        photoRow.addView(avatarView, new LinearLayout.LayoutParams(AndroidUtilities.dp(56), AndroidUtilities.dp(56)));
        avatarButton = button(context, getString(R.string.JamgramMockSetPhoto), color(Theme.key_windowBackgroundGray), color(Theme.key_windowBackgroundWhiteBlueText4));
        avatarButton.setOnClickListener(v -> pick(PICK_AVATAR, "image/*"));
        removeAvatarButton = button(context, getString(R.string.JamgramMockRemovePhoto), color(Theme.key_windowBackgroundGray), color(Theme.key_text_RedRegular));
        removeAvatarButton.setOnClickListener(v -> {
            draft.avatarId = 0;
            showAvatar();
        });
        LinearLayout.LayoutParams bp = new LinearLayout.LayoutParams(0, AndroidUtilities.dp(40), 1f);
        bp.leftMargin = AndroidUtilities.dp(12);
        photoRow.addView(avatarButton, bp);
        LinearLayout.LayoutParams bp2 = new LinearLayout.LayoutParams(0, AndroidUtilities.dp(40), 1f);
        bp2.leftMargin = AndroidUtilities.dp(8);
        photoRow.addView(removeAvatarButton, bp2);
        LinearLayout.LayoutParams rowLp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        rowLp.topMargin = AndroidUtilities.dp(10);
        person.addView(photoRow, rowLp);

        firstName = input(context, getString(R.string.JamgramMockFirstName), draft.firstName);
        person.addView(firstName);
        lastName = input(context, getString(R.string.JamgramMockLastName), draft.lastName);
        person.addView(lastName);
        online = checkbox(context, getString(R.string.JamgramMockOnline), draft.online);
        person.addView(online);
        showAvatar();

        LinearLayout messages = section(context, root, getString(R.string.JamgramMockMessages));
        messageList = new LinearLayout(context);
        messageList.setOrientation(LinearLayout.VERTICAL);
        messages.addView(messageList);
        Button add = button(context, getString(R.string.JamgramMockAddMessage), color(Theme.key_featuredStickers_addButton), color(Theme.key_featuredStickers_buttonText));
        add.setOnClickListener(v -> editMessage(null));
        messages.addView(add, buttonParams());

        if (draft.userId != 0) {
            Button delete = button(context, getString(R.string.JamgramMockDeleteChat), color(Theme.key_text_RedRegular), 0xffffffff);
            delete.setOnClickListener(v -> confirmDelete());
            LinearLayout danger = section(context, root, null);
            danger.addView(delete, buttonParams());
        }

        renderMessages();
        fragmentView = scroll;
        if (openMessageId != 0) {
            MockChats.Message target = draft.find(openMessageId);
            openMessageId = 0;
            if (target != null) {
                AndroidUtilities.runOnUIThread(() -> editMessage(target), 300);
            }
        }
        return fragmentView;
    }

    // ---- building blocks ----

    private TextView note(Context context, String text) {
        TextView t = new TextView(context);
        t.setText(text);
        t.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 14);
        t.setTextColor(color(Theme.key_windowBackgroundWhiteGrayText));
        t.setPadding(AndroidUtilities.dp(21), AndroidUtilities.dp(14), AndroidUtilities.dp(21), AndroidUtilities.dp(6));
        return t;
    }

    private LinearLayout section(Context context, LinearLayout root, String title) {
        LinearLayout box = new LinearLayout(context);
        box.setOrientation(LinearLayout.VERTICAL);
        box.setBackgroundColor(color(Theme.key_windowBackgroundWhite));
        box.setPadding(AndroidUtilities.dp(21), AndroidUtilities.dp(title == null ? 8 : 14), AndroidUtilities.dp(21), AndroidUtilities.dp(10));
        if (title != null) {
            TextView header = new TextView(context);
            header.setText(title);
            header.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 15);
            header.setTypeface(AndroidUtilities.bold());
            header.setTextColor(color(Theme.key_windowBackgroundWhiteBlueHeader));
            box.addView(header);
        }
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT);
        lp.topMargin = AndroidUtilities.dp(12);
        root.addView(box, lp);
        return box;
    }

    private EditText input(Context context, String hint, String value) {
        EditText e = new EditText(context);
        e.setHint(hint);
        e.setText(value);
        e.setSingleLine(true);
        e.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_WORDS);
        e.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 17);
        e.setTextColor(color(Theme.key_windowBackgroundWhiteBlackText));
        e.setHintTextColor(color(Theme.key_windowBackgroundWhiteHintText));
        e.setBackgroundTintList(ColorStateList.valueOf(color(Theme.key_windowBackgroundWhiteInputField)));
        return e;
    }

    private CheckBox checkbox(Context context, String label, boolean checked) {
        CheckBox c = new CheckBox(context);
        c.setText(label);
        c.setChecked(checked);
        c.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 16);
        c.setTextColor(color(Theme.key_windowBackgroundWhiteBlackText));
        c.setButtonTintList(ColorStateList.valueOf(color(Theme.key_checkbox)));
        return c;
    }

    private RadioButton radio(Context context, String label) {
        RadioButton r = new RadioButton(context);
        r.setId(View.generateViewId());
        r.setText(label);
        r.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 15);
        r.setTextColor(color(Theme.key_windowBackgroundWhiteBlackText));
        r.setButtonTintList(ColorStateList.valueOf(color(Theme.key_checkbox)));
        r.setPadding(0, 0, AndroidUtilities.dp(14), 0);
        return r;
    }

    private RadioGroup radios(Context context, RadioButton... options) {
        RadioGroup group = new RadioGroup(context);
        group.setOrientation(RadioGroup.HORIZONTAL);
        for (RadioButton r : options) {
            group.addView(r);
        }
        return group;
    }

    private Button button(Context context, String label, int background, int textColor) {
        Button b = new Button(context);
        b.setText(label);
        b.setAllCaps(false);
        b.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 15);
        b.setTypeface(AndroidUtilities.bold());
        b.setTextColor(textColor);
        b.setBackground(Theme.createSimpleSelectorRoundRectDrawable(AndroidUtilities.dp(8), background, Theme.multAlpha(background, 0.8f)));
        return b;
    }

    private LinearLayout.LayoutParams buttonParams() {
        LinearLayout.LayoutParams lp = new LinearLayout.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, AndroidUtilities.dp(44));
        lp.topMargin = AndroidUtilities.dp(10);
        return lp;
    }

    // ---- profile photo ----

    private void showAvatar() {
        Bitmap bitmap = draft.avatarId == 0 ? null : BitmapFactory.decodeFile(MockChats.mediaFile(draft.avatarId).getPath());
        if (bitmap != null) {
            avatarView.setImageBitmap(bitmap);
            avatarView.setBackground(null);
        } else {
            avatarView.setImageDrawable(null);
            avatarView.setBackgroundColor(color(Theme.key_windowBackgroundGray));
        }
        removeAvatarButton.setVisibility(draft.avatarId == 0 ? View.GONE : View.VISIBLE);
    }

    // ---- picking files ----

    private void pick(int requestCode, String type) {
        Intent intent = new Intent(Intent.ACTION_OPEN_DOCUMENT);
        intent.addCategory(Intent.CATEGORY_OPENABLE);
        intent.setType(type);
        try {
            startActivityForResult(intent, requestCode);
        } catch (Exception e) {
            FileLog.e(e);
            Toast.makeText(getParentActivity(), getString(R.string.JamgramMockFileFailed), Toast.LENGTH_SHORT).show();
        }
    }

    @Override
    public void onActivityResultFragment(int requestCode, int resultCode, Intent data) {
        if ((requestCode != PICK_ATTACHMENT && requestCode != PICK_AVATAR) || resultCode != Activity.RESULT_OK || data == null || data.getData() == null) {
            return;
        }
        Context context = getParentActivity();
        Uri uri = data.getData();
        String mime = context.getContentResolver().getType(uri);
        String name = displayName(context, uri);
        Utilities.globalQueue.postRunnable(() -> {
            File temp = new File(context.getCacheDir(), "jamgram_mock_pick_" + System.nanoTime());
            JsonObject info = null;
            long avatar = 0;
            try (InputStream in = context.getContentResolver().openInputStream(uri); OutputStream out = new FileOutputStream(temp)) {
                byte[] buf = new byte[64 * 1024];
                int n;
                while (in != null && (n = in.read(buf)) > 0) {
                    out.write(buf, 0, n);
                }
                out.close();
                if (requestCode == PICK_AVATAR) {
                    avatar = MockChats.storeAvatar(temp);
                } else {
                    info = MockChats.storeFile(temp, mime, name, false);
                }
            } catch (Exception e) {
                FileLog.e(e);
            } finally {
                //noinspection ResultOfMethodCallIgnored
                temp.delete();
            }
            final JsonObject stored = info;
            final long avatarId = avatar;
            AndroidUtilities.runOnUIThread(() -> {
                if (requestCode == PICK_AVATAR) {
                    if (avatarId == 0) {
                        Toast.makeText(context, getString(R.string.JamgramMockFileFailed), Toast.LENGTH_SHORT).show();
                        return;
                    }
                    draftFiles.add(avatarId);
                    draft.avatarId = avatarId;
                    showAvatar();
                } else if (stored == null) {
                    Toast.makeText(context, getString(R.string.JamgramMockFileFailed), Toast.LENGTH_SHORT).show();
                } else {
                    draftFiles.add(stored.get("id").getAsLong());
                    if (stored.has("thumb_id")) {
                        draftFiles.add(stored.get("thumb_id").getAsLong());
                    }
                    if (attachmentTarget != null) {
                        attachmentTarget.run(stored);
                    }
                }
            });
        });
    }

    private static String displayName(Context context, Uri uri) {
        try (Cursor c = context.getContentResolver().query(uri, new String[]{OpenableColumns.DISPLAY_NAME}, null, null, null)) {
            if (c != null && c.moveToFirst()) {
                return c.getString(0);
            }
        } catch (Exception ignored) {
        }
        return uri.getLastPathSegment();
    }

    // ---- entries ----

    private static String mediaLabel(JsonObject media) {
        if (media == null) {
            return null;
        }
        String type = media.has("type") ? media.get("type").getAsString() : "";
        String name = media.has("name") ? media.get("name").getAsString() : "";
        switch (type) {
            case "photo":
                return "🖼 " + getString(R.string.AttachPhoto);
            case "video":
                return "🎬 " + getString(R.string.AttachVideo);
            case "audio":
                return "🎵 " + (TextUtils.isEmpty(name) ? getString(R.string.AttachMusic) : name);
            default:
                return "📎 " + (TextUtils.isEmpty(name) ? getString(R.string.AttachDocument) : name);
        }
    }

    private String callLabel(MockChats.Call call) {
        String kind = getString(call.video ? R.string.JamgramMockVideoCall : R.string.JamgramMockKindCall);
        switch (call.reason) {
            case "missed":
                return "📞 " + kind + " · " + getString(R.string.JamgramMockCallMissed);
            case "busy":
                return "📞 " + kind + " · " + getString(R.string.JamgramMockCallDeclined);
            default:
                return "📞 " + kind + " · " + Math.max(1, Math.round(call.duration / 60f)) + " min";
        }
    }

    private void sortDraft() {
        Collections.sort(draft.messages, Comparator.comparingInt(m -> m.date));
    }

    private void renderMessages() {
        messageList.removeAllViews();
        Context context = getContext();
        if (draft.messages.isEmpty()) {
            messageList.addView(note(context, getString(R.string.JamgramMockNoMessages)));
            return;
        }
        SimpleDateFormat when = new SimpleDateFormat("d MMM yyyy, HH:mm", Locale.getDefault());
        String name = TextUtils.isEmpty(firstName.getText()) ? getString(R.string.JamgramMockPerson) : firstName.getText().toString().trim();
        for (MockChats.Message m : draft.messages) {
            LinearLayout row = new LinearLayout(context);
            row.setOrientation(LinearLayout.VERTICAL);
            row.setPadding(0, AndroidUtilities.dp(10), 0, AndroidUtilities.dp(10));
            row.setBackground(Theme.getSelectorDrawable(false));
            StringBuilder meta = new StringBuilder(m.out ? getString(R.string.JamgramMockYou) : name).append(" · ").append(when.format(new Date(m.date * 1000L)));
            if (m.call == null) {
                if (m.out) {
                    meta.append(m.read ? "  ✓✓" : "  ✓");
                }
                if (m.edited) {
                    meta.append(" · ").append(getString(R.string.JamgramMockEditedTag));
                }
                if (m.pinned) {
                    meta.append(" · ").append(getString(R.string.JamgramMockPinnedTag));
                }
                if (!TextUtils.isEmpty(m.myReaction) || !TextUtils.isEmpty(m.theirReaction)) {
                    meta.append("  ").append(m.myReaction == null ? "" : m.myReaction).append(m.theirReaction == null ? "" : m.theirReaction);
                }
            }
            TextView metaView = new TextView(context);
            metaView.setText(meta);
            metaView.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 13);
            metaView.setTextColor(color(m.out ? Theme.key_windowBackgroundWhiteBlueText4 : Theme.key_windowBackgroundWhiteGrayText));
            row.addView(metaView);
            String body;
            if (m.call != null) {
                body = callLabel(m.call);
            } else {
                String label = mediaLabel(m.media);
                body = label == null ? m.text : m.text.isEmpty() ? label : label + "\n" + m.text;
            }
            TextView text = new TextView(context);
            text.setText(body);
            text.setMaxLines(3);
            text.setEllipsize(TextUtils.TruncateAt.END);
            text.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 16);
            text.setTextColor(color(Theme.key_windowBackgroundWhiteBlackText));
            row.addView(text);
            row.setOnClickListener(v -> editMessage(m));
            messageList.addView(row);
        }
    }

    private void editMessage(MockChats.Message existing) {
        editMessage(existing, null);
    }

    /**
     * Adds an entry (existing == null) or edits one in the draft. working carries the values of a form that was closed
     * to pick a file: the app dismisses dialogs while the system file picker is in front.
     */
    private void editMessage(MockChats.Message existing, MockChats.Message working) {
        Context context = getParentActivity();
        if (context == null) {
            return;
        }
        final boolean fresh = working == null;
        final MockChats.Message m = working != null ? working : existing != null ? existing.copy() : new MockChats.Message();
        if (existing == null && fresh) {
            MockChats.Message last = draft.top();
            m.date = last != null ? last.date + 60 : (int) (System.currentTimeMillis() / 1000);
            m.out = last != null && !last.out; // alternate sides by default
        }

        ScrollView scroll = new ScrollView(context);
        LinearLayout form = new LinearLayout(context);
        form.setOrientation(LinearLayout.VERTICAL);
        form.setPadding(AndroidUtilities.dp(24), AndroidUtilities.dp(4), AndroidUtilities.dp(24), 0);
        scroll.addView(form);

        RadioButton them = radio(context, getString(R.string.JamgramMockFromThem));
        RadioButton me = radio(context, getString(R.string.JamgramMockFromMe));
        form.addView(radios(context, them, me));
        (m.out ? me : them).setChecked(true);

        RadioButton kindMessage = radio(context, getString(R.string.JamgramMockKindMessage));
        RadioButton kindCall = radio(context, getString(R.string.JamgramMockKindCall));
        RadioGroup kind = radios(context, kindMessage, kindCall);
        form.addView(kind);
        (m.call != null ? kindCall : kindMessage).setChecked(true);

        // Message fields.
        LinearLayout messageFields = new LinearLayout(context);
        messageFields.setOrientation(LinearLayout.VERTICAL);
        EditText text = input(context, getString(R.string.JamgramMockText), m.text);
        text.setSingleLine(false);
        text.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_MULTI_LINE | InputType.TYPE_TEXT_FLAG_CAP_SENTENCES);
        text.setMaxLines(6);
        messageFields.addView(text);
        final JsonObject[] media = {m.media};
        TextView attached = new TextView(context);
        attached.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 14);
        attached.setTextColor(color(Theme.key_windowBackgroundWhiteGrayText));
        Button attach = button(context, getString(R.string.JamgramMockAttach), color(Theme.key_windowBackgroundGray), color(Theme.key_windowBackgroundWhiteBlueText4));
        Button detach = button(context, getString(R.string.JamgramMockRemoveAttachment), color(Theme.key_windowBackgroundGray), color(Theme.key_text_RedRegular));
        Runnable showMedia = () -> {
            String label = mediaLabel(media[0]);
            attached.setText(label == null ? "" : formatString(R.string.JamgramMockAttachment, label));
            attached.setVisibility(label == null ? View.GONE : View.VISIBLE);
            detach.setVisibility(label == null ? View.GONE : View.VISIBLE);
        };
        final AlertDialog[] shown = new AlertDialog[1];
        final Runnable[] collect = new Runnable[1];
        attach.setOnClickListener(v -> {
            collect[0].run();
            attachmentTarget = info -> {
                m.media = info;
                if (shown[0] != null && shown[0].isShowing()) {
                    shown[0].dismiss();
                }
                editMessage(existing, m);
            };
            pick(PICK_ATTACHMENT, "*/*");
        });
        detach.setOnClickListener(v -> {
            media[0] = null;
            showMedia.run();
        });
        messageFields.addView(attached);
        messageFields.addView(attach, buttonParams());
        messageFields.addView(detach, buttonParams());
        showMedia.run();
        CheckBox read = checkbox(context, getString(R.string.JamgramMockRead), m.read);
        CheckBox edited = checkbox(context, getString(R.string.JamgramMockEdited), m.edited);
        CheckBox pinned = checkbox(context, getString(R.string.JamgramMockPinned), m.pinned);
        messageFields.addView(read);
        messageFields.addView(edited);
        messageFields.addView(pinned);
        EditText myReaction = input(context, getString(R.string.JamgramMockMyReaction), m.myReaction == null ? "" : m.myReaction);
        EditText theirReaction = input(context, getString(R.string.JamgramMockTheirReaction), m.theirReaction == null ? "" : m.theirReaction);
        messageFields.addView(myReaction);
        messageFields.addView(theirReaction);
        form.addView(messageFields);

        // Call fields.
        LinearLayout callFields = new LinearLayout(context);
        callFields.setOrientation(LinearLayout.VERTICAL);
        MockChats.Call call = m.call != null ? m.call : new MockChats.Call();
        CheckBox video = checkbox(context, getString(R.string.JamgramMockVideoCall), call.video);
        callFields.addView(video);
        RadioButton answered = radio(context, getString(R.string.JamgramMockCallAnswered));
        RadioButton missed = radio(context, getString(R.string.JamgramMockCallMissed));
        RadioButton declined = radio(context, getString(R.string.JamgramMockCallDeclined));
        RadioGroup outcome = radios(context, answered, missed, declined);
        outcome.setOrientation(RadioGroup.VERTICAL);
        callFields.addView(outcome);
        ("missed".equals(call.reason) ? missed : "busy".equals(call.reason) ? declined : answered).setChecked(true);
        EditText minutes = input(context, getString(R.string.JamgramMockCallMinutes), call.duration > 0 ? Integer.toString(Math.max(1, Math.round(call.duration / 60f))) : "");
        minutes.setInputType(InputType.TYPE_CLASS_NUMBER);
        callFields.addView(minutes);
        outcome.setOnCheckedChangeListener((g, id) -> minutes.setVisibility(id == answered.getId() ? View.VISIBLE : View.GONE));
        minutes.setVisibility(answered.isChecked() ? View.VISIBLE : View.GONE);
        form.addView(callFields);

        Runnable showKind = () -> {
            boolean isCall = kindCall.isChecked();
            messageFields.setVisibility(isCall ? View.GONE : View.VISIBLE);
            callFields.setVisibility(isCall ? View.VISIBLE : View.GONE);
            read.setVisibility(me.isChecked() ? View.VISIBLE : View.GONE);
        };
        kind.setOnCheckedChangeListener((g, id) -> showKind.run());
        ((RadioGroup) them.getParent()).setOnCheckedChangeListener((g, id) -> showKind.run());
        showKind.run();

        // When.
        final Calendar when = Calendar.getInstance();
        when.setTimeInMillis(m.date * 1000L);
        LinearLayout dateRow = new LinearLayout(context);
        dateRow.setOrientation(LinearLayout.HORIZONTAL);
        Button dateButton = button(context, "", color(Theme.key_windowBackgroundGray), color(Theme.key_windowBackgroundWhiteBlackText));
        Button timeButton = button(context, "", color(Theme.key_windowBackgroundGray), color(Theme.key_windowBackgroundWhiteBlackText));
        Runnable showWhen = () -> {
            dateButton.setText(new SimpleDateFormat("d MMM yyyy", Locale.getDefault()).format(when.getTime()));
            timeButton.setText(new SimpleDateFormat("HH:mm", Locale.getDefault()).format(when.getTime()));
        };
        showWhen.run();
        dateButton.setOnClickListener(v -> new DatePickerDialog(context, (picker, y, mo, d) -> {
            when.set(y, mo, d);
            showWhen.run();
        }, when.get(Calendar.YEAR), when.get(Calendar.MONTH), when.get(Calendar.DAY_OF_MONTH)).show());
        timeButton.setOnClickListener(v -> new TimePickerDialog(context, (picker, h, min) -> {
            when.set(Calendar.HOUR_OF_DAY, h);
            when.set(Calendar.MINUTE, min);
            when.set(Calendar.SECOND, 0);
            showWhen.run();
        }, when.get(Calendar.HOUR_OF_DAY), when.get(Calendar.MINUTE), android.text.format.DateFormat.is24HourFormat(context)).show());
        LinearLayout.LayoutParams half = new LinearLayout.LayoutParams(0, AndroidUtilities.dp(40), 1f);
        half.topMargin = AndroidUtilities.dp(8);
        LinearLayout.LayoutParams half2 = new LinearLayout.LayoutParams(0, AndroidUtilities.dp(40), 1f);
        half2.topMargin = AndroidUtilities.dp(8);
        half2.leftMargin = AndroidUtilities.dp(8);
        dateRow.addView(dateButton, half);
        dateRow.addView(timeButton, half2);
        form.addView(dateRow);

        collect[0] = () -> {
            m.out = me.isChecked();
            m.date = (int) (when.getTimeInMillis() / 1000);
            m.text = text.getText().toString();
            m.media = media[0];
            m.read = read.isChecked();
            m.edited = edited.isChecked();
            m.pinned = pinned.isChecked();
            m.myReaction = emptyToNull(myReaction.getText().toString());
            m.theirReaction = emptyToNull(theirReaction.getText().toString());
        };

        AlertDialog.Builder builder = new AlertDialog.Builder(context, getResourceProvider());
        builder.setTitle(getString(existing == null ? R.string.JamgramMockAddMessage : R.string.JamgramMockEditMessage));
        builder.setView(scroll);
        builder.setPositiveButton(getString(existing == null ? R.string.JamgramMockAdd : R.string.JamgramMockSave), (dialog, which) -> {
            m.out = me.isChecked();
            m.date = (int) (when.getTimeInMillis() / 1000);
            if (kindCall.isChecked()) {
                MockChats.Call c = new MockChats.Call();
                c.video = video.isChecked();
                c.reason = missed.isChecked() ? "missed" : declined.isChecked() ? "busy" : "hangup";
                int mins = 1;
                try {
                    mins = Math.max(1, Integer.parseInt(minutes.getText().toString().trim()));
                } catch (NumberFormatException ignored) {
                }
                c.duration = "hangup".equals(c.reason) ? mins * 60 : 0;
                m.call = c;
                m.text = "";
                m.media = null;
                m.myReaction = null;
                m.theirReaction = null;
                m.pinned = false;
            } else {
                String body = text.getText().toString();
                if (body.trim().isEmpty() && media[0] == null) {
                    Toast.makeText(context, getString(R.string.JamgramMockNeedText), Toast.LENGTH_SHORT).show();
                    return;
                }
                m.call = null;
                m.text = body;
                m.media = media[0];
                m.read = read.isChecked();
                m.edited = edited.isChecked();
                m.pinned = pinned.isChecked();
                m.myReaction = emptyToNull(myReaction.getText().toString());
                m.theirReaction = emptyToNull(theirReaction.getText().toString());
            }
            if (existing != null) {
                draft.messages.set(draft.messages.indexOf(existing), m);
            } else {
                draft.messages.add(m);
            }
            sortDraft();
            renderMessages();
        });
        builder.setNegativeButton(getString(R.string.JamgramMockCancel), null);
        if (existing != null) {
            builder.setNeutralButton(getString(R.string.JamgramMockDelete), (dialog, which) -> {
                draft.messages.remove(existing);
                renderMessages();
            });
        }
        shown[0] = builder.create();
        showDialog(shown[0]);
    }

    private static String emptyToNull(String s) {
        s = s == null ? "" : s.trim();
        return s.isEmpty() ? null : s;
    }

    // ---- saving ----

    private void save() {
        draft.firstName = firstName.getText().toString().trim();
        draft.lastName = lastName.getText().toString().trim();
        draft.online = online.isChecked();
        if (draft.firstName.isEmpty()) {
            Toast.makeText(getParentActivity(), getString(R.string.JamgramMockNeedName), Toast.LENGTH_SHORT).show();
            return;
        }
        if (draft.messages.isEmpty()) {
            Toast.makeText(getParentActivity(), getString(R.string.JamgramMockNeedMessage), Toast.LENGTH_SHORT).show();
            return;
        }
        MockChats.Chat stored = MockChats.save(draft);
        saved = true;
        MockChats.applyToClient(currentAccount, stored.userId);
        // Close any open copy of this chat, then show the saved version in its place.
        if (getParentLayout() != null) {
            for (BaseFragment f : new ArrayList<>(getParentLayout().getFragmentStack())) {
                if (f instanceof ChatActivity && ((ChatActivity) f).getDialogId() == stored.userId) {
                    f.removeSelfFromStack();
                }
            }
        }
        Bundle args = new Bundle();
        args.putLong("user_id", stored.userId);
        presentFragment(new ChatActivity(args), true);
    }

    private void confirmDelete() {
        AlertDialog.Builder builder = new AlertDialog.Builder(getParentActivity(), getResourceProvider());
        builder.setTitle(getString(R.string.JamgramMockDeleteChat));
        builder.setMessage(getString(R.string.JamgramMockDeleteChatInfo));
        builder.setPositiveButton(getString(R.string.JamgramMockDelete), (dialog, which) -> {
            long userId = draft.userId;
            MockChats.delete(userId);
            if (getParentLayout() != null) {
                for (BaseFragment f : new ArrayList<>(getParentLayout().getFragmentStack())) {
                    if (f instanceof ChatActivity && ((ChatActivity) f).getDialogId() == userId) {
                        f.removeSelfFromStack();
                    }
                }
            }
            MessagesController.getInstance(currentAccount).deleteDialog(userId, 0);
            finishFragment();
        });
        builder.setNegativeButton(getString(R.string.JamgramMockCancel), null);
        showDialog(builder.create());
    }
}
