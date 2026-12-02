package org.telegram.ui;

import android.content.Context;
import android.os.Bundle;
import android.text.InputFilter;
import android.text.InputType;
import android.util.TypedValue;
import android.view.Gravity;
import android.view.View;
import android.view.ViewGroup;
import android.view.inputmethod.EditorInfo;
import android.widget.FrameLayout;
import android.widget.LinearLayout;
import android.widget.ScrollView;
import android.widget.TextView;

import com.google.gson.JsonObject;

import org.telegram.jamgram.JamgramApi;
import org.telegram.jamgram.JamgramRealtime;
import org.telegram.jamgram.JamgramSession;
import org.telegram.jamgram.TlConverter;
import org.telegram.messenger.AndroidUtilities;
import org.telegram.messenger.ContactsController;
import org.telegram.messenger.LocaleController;
import org.telegram.messenger.MessagesController;
import org.telegram.messenger.MessagesStorage;
import org.telegram.messenger.NotificationCenter;
import org.telegram.messenger.R;
import org.telegram.messenger.UserConfig;
import org.telegram.messenger.Utilities;
import org.telegram.tgnet.ConnectionsManager;
import org.telegram.tgnet.TLRPC;
import org.telegram.ui.ActionBar.BaseFragment;
import org.telegram.ui.ActionBar.Theme;
import org.telegram.ui.Components.EditTextBoldCursor;
import org.telegram.ui.Components.LayoutHelper;
import org.telegram.ui.Components.OutlineTextContainerView;

import java.util.ArrayList;

/**
 * Login. It opens on the admin password (typed once; the session then renews itself). Email login stays one tap
 * away: enter email, enter the emailed code, and (for new accounts) enter a name.
 */
public class JamgramLoginActivity extends BaseFragment {

    private static final int STEP_EMAIL = 0;
    private static final int STEP_CODE = 1;
    private static final int STEP_NAME = 2;
    private static final int STEP_PASSWORD = 3;
    private static final long RESEND_DELAY_MS = 30_000;

    private interface ApiCall<T> {
        T call() throws JamgramApi.ApiException;
    }

    private interface Result<T> {
        void run(T value);
    }

    private int step = STEP_PASSWORD;
    private String email = "";
    private int codeLength = 5;
    private boolean busy;
    private long resendAvailableAt;
    private boolean newAccount;

    private TextView titleView;
    private TextView subtitleView;
    private TextView errorView;
    private TextView primaryButton;
    private TextView resendView;
    private TextView changeEmailView;
    private TextView switchModeView;
    private OutlineTextContainerView outline1;
    private OutlineTextContainerView outline2;
    private EditTextBoldCursor field1;
    private EditTextBoldCursor field2;

    private final Runnable resendTicker = new Runnable() {
        @Override
        public void run() {
            updateResendView();
            if (step == STEP_CODE && System.currentTimeMillis() < resendAvailableAt) {
                AndroidUtilities.runOnUIThread(this, 1000);
            }
        }
    };

    @Override
    public boolean isSwipeBackEnabled(android.view.MotionEvent event) {
        return false;
    }

    @Override
    public boolean onBackPressed(boolean invoked) {
        if (step == STEP_CODE) {
            if (invoked) {
                showStep(STEP_EMAIL);
            }
            return false;
        }
        return step != STEP_NAME;
    }

    @Override
    public View createView(Context context) {
        actionBar.setAddToContainer(false);
        FrameLayout frame = new FrameLayout(context);
        frame.setBackgroundColor(Theme.getColor(Theme.key_windowBackgroundWhite));
        fragmentView = frame;

        ScrollView scroll = new ScrollView(context);
        scroll.setFillViewport(true);
        frame.addView(scroll, LayoutHelper.createFrame(LayoutHelper.MATCH_PARENT, LayoutHelper.MATCH_PARENT));

        LinearLayout column = new LinearLayout(context);
        column.setOrientation(LinearLayout.VERTICAL);
        column.setPadding(AndroidUtilities.dp(24), AndroidUtilities.dp(96), AndroidUtilities.dp(24), AndroidUtilities.dp(24));
        scroll.addView(column, new ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.WRAP_CONTENT));

        titleView = new TextView(context);
        titleView.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 24);
        titleView.setTypeface(AndroidUtilities.bold());
        titleView.setGravity(Gravity.CENTER_HORIZONTAL);
        titleView.setTextColor(Theme.getColor(Theme.key_windowBackgroundWhiteBlackText));
        column.addView(titleView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT));

        subtitleView = new TextView(context);
        subtitleView.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 15);
        subtitleView.setGravity(Gravity.CENTER_HORIZONTAL);
        subtitleView.setLineSpacing(AndroidUtilities.dp(2), 1.0f);
        subtitleView.setTextColor(Theme.getColor(Theme.key_windowBackgroundWhiteGrayText6));
        column.addView(subtitleView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, 0, 12, 0, 0));

        outline1 = new OutlineTextContainerView(context);
        field1 = newField(context, outline1);
        column.addView(outline1, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, 58, 0, 32, 0, 0));

        outline2 = new OutlineTextContainerView(context);
        field2 = newField(context, outline2);
        column.addView(outline2, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, 58, 0, 16, 0, 0));

        errorView = new TextView(context);
        errorView.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 14);
        errorView.setGravity(Gravity.CENTER_HORIZONTAL);
        errorView.setTextColor(Theme.getColor(Theme.key_text_RedRegular));
        errorView.setVisibility(View.GONE);
        column.addView(errorView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, 0, 16, 0, 0));

        primaryButton = new TextView(context);
        primaryButton.setGravity(Gravity.CENTER);
        primaryButton.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 16);
        primaryButton.setTypeface(AndroidUtilities.bold());
        primaryButton.setTextColor(Theme.getColor(Theme.key_featuredStickers_buttonText));
        primaryButton.setBackground(Theme.createSimpleSelectorRoundRectDrawable(AndroidUtilities.dp(8),
                Theme.getColor(Theme.key_featuredStickers_addButton), Theme.getColor(Theme.key_featuredStickers_addButtonPressed)));
        primaryButton.setOnClickListener(v -> onPrimary());
        column.addView(primaryButton, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, 50, 0, 24, 0, 0));

        resendView = linkView(context);
        resendView.setOnClickListener(v -> resendCode());
        column.addView(resendView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, 0, 16, 0, 0));

        changeEmailView = linkView(context);
        changeEmailView.setText(LocaleController.getString(R.string.JamgramLoginChangeEmail));
        changeEmailView.setOnClickListener(v -> showStep(STEP_EMAIL));
        column.addView(changeEmailView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, 0, 4, 0, 0));

        switchModeView = linkView(context);
        switchModeView.setOnClickListener(v -> showStep(step == STEP_PASSWORD ? STEP_EMAIL : STEP_PASSWORD));
        column.addView(switchModeView, LayoutHelper.createLinear(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, 0, 4, 0, 0));

        showStep(STEP_PASSWORD);
        return fragmentView;
    }

    private TextView linkView(Context context) {
        TextView v = new TextView(context);
        v.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 15);
        v.setGravity(Gravity.CENTER);
        v.setPadding(AndroidUtilities.dp(8), AndroidUtilities.dp(10), AndroidUtilities.dp(8), AndroidUtilities.dp(10));
        v.setTextColor(Theme.getColor(Theme.key_windowBackgroundWhiteBlueText4));
        return v;
    }

    private EditTextBoldCursor newField(Context context, OutlineTextContainerView outline) {
        EditTextBoldCursor field = new EditTextBoldCursor(context);
        field.setCursorSize(AndroidUtilities.dp(20));
        field.setCursorWidth(1.5f);
        field.setTextSize(TypedValue.COMPLEX_UNIT_DIP, 17);
        field.setMaxLines(1);
        field.setBackground(null);
        field.setTextColor(Theme.getColor(Theme.key_windowBackgroundWhiteBlackText));
        field.setPadding(AndroidUtilities.dp(16), AndroidUtilities.dp(16), AndroidUtilities.dp(16), AndroidUtilities.dp(16));
        field.setOnFocusChangeListener((v, hasFocus) -> outline.animateSelection(hasFocus ? 1f : 0f));
        field.setOnEditorActionListener((tv, action, event) -> {
            if (action == EditorInfo.IME_ACTION_NEXT || action == EditorInfo.IME_ACTION_DONE) {
                onPrimary();
                return true;
            }
            return false;
        });
        outline.attachEditText(field);
        outline.addView(field, LayoutHelper.createFrame(LayoutHelper.MATCH_PARENT, LayoutHelper.WRAP_CONTENT, Gravity.TOP));
        return field;
    }

    private void showStep(int newStep) {
        step = newStep;
        showError(null);
        AndroidUtilities.cancelRunOnUIThread(resendTicker);
        outline2.setVisibility(View.GONE);
        resendView.setVisibility(View.GONE);
        changeEmailView.setVisibility(View.GONE);
        switchModeView.setVisibility(step == STEP_PASSWORD || step == STEP_EMAIL ? View.VISIBLE : View.GONE);
        switchModeView.setText(LocaleController.getString(step == STEP_PASSWORD ? R.string.JamgramLoginUseEmail : R.string.JamgramLoginUsePassword));
        field1.setFilters(new InputFilter[0]);
        field1.setImeOptions(EditorInfo.IME_ACTION_NEXT | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
        field2.setImeOptions(EditorInfo.IME_ACTION_DONE | EditorInfo.IME_FLAG_NO_EXTRACT_UI);

        if (step == STEP_PASSWORD) {
            titleView.setText(LocaleController.getString(R.string.JamgramLoginPasswordTitle));
            subtitleView.setText(LocaleController.getString(R.string.JamgramLoginPasswordSubtitle));
            outline1.setText(LocaleController.getString(R.string.JamgramLoginPasswordHint));
            field1.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_PASSWORD);
            field1.setTransformationMethod(android.text.method.PasswordTransformationMethod.getInstance());
            field1.setImeOptions(EditorInfo.IME_ACTION_DONE | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
            field1.setText("");
            primaryButton.setText(LocaleController.getString(R.string.JamgramLoginContinue));
        } else if (step == STEP_EMAIL) {
            field1.setTransformationMethod(null);
            titleView.setText(LocaleController.getString(R.string.JamgramLoginEmailTitle));
            subtitleView.setText(LocaleController.getString(R.string.JamgramLoginEmailSubtitle));
            outline1.setText(LocaleController.getString(R.string.JamgramLoginEmailHint));
            field1.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_VARIATION_EMAIL_ADDRESS);
            field1.setText(email);
            field1.setSelection(field1.length());
            primaryButton.setText(LocaleController.getString(R.string.JamgramLoginContinue));
        } else if (step == STEP_CODE) {
            field1.setTransformationMethod(null);
            titleView.setText(LocaleController.getString(R.string.JamgramLoginCodeTitle));
            subtitleView.setText(LocaleController.formatString(R.string.JamgramLoginCodeSubtitle, codeLength, email));
            outline1.setText(LocaleController.getString(R.string.JamgramLoginCodeHint));
            field1.setInputType(InputType.TYPE_CLASS_NUMBER);
            field1.setFilters(new InputFilter[]{new InputFilter.LengthFilter(codeLength)});
            field1.setText("");
            primaryButton.setText(LocaleController.getString(R.string.JamgramLoginContinue));
            resendView.setVisibility(View.VISIBLE);
            changeEmailView.setVisibility(View.VISIBLE);
            resendAvailableAt = System.currentTimeMillis() + RESEND_DELAY_MS;
            resendTicker.run();
        } else {
            field1.setTransformationMethod(null);
            titleView.setText(LocaleController.getString(R.string.JamgramLoginNameTitle));
            subtitleView.setText(LocaleController.getString(R.string.JamgramLoginNameSubtitle));
            outline1.setText(LocaleController.getString(R.string.JamgramLoginFirstName));
            outline2.setText(LocaleController.getString(R.string.JamgramLoginLastName));
            outline2.setVisibility(View.VISIBLE);
            field1.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_WORDS | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
            field2.setInputType(InputType.TYPE_CLASS_TEXT | InputType.TYPE_TEXT_FLAG_CAP_WORDS | InputType.TYPE_TEXT_FLAG_NO_SUGGESTIONS);
            field1.setText("");
            field2.setText("");
            field1.setImeOptions(EditorInfo.IME_ACTION_NEXT | EditorInfo.IME_FLAG_NO_EXTRACT_UI);
            primaryButton.setText(LocaleController.getString(R.string.JamgramLoginContinue));
        }
        setBusy(false);
        field1.requestFocus();
        AndroidUtilities.showKeyboard(field1);
    }

    private void updateResendView() {
        long left = resendAvailableAt - System.currentTimeMillis();
        if (left > 0) {
            resendView.setText(LocaleController.formatString(R.string.JamgramLoginResendIn, (int) Math.ceil(left / 1000.0)));
            resendView.setEnabled(false);
            resendView.setAlpha(0.6f);
        } else {
            resendView.setText(LocaleController.getString(R.string.JamgramLoginResend));
            resendView.setEnabled(true);
            resendView.setAlpha(1f);
        }
    }

    private void setBusy(boolean value) {
        busy = value;
        primaryButton.setEnabled(!value);
        primaryButton.setAlpha(value ? 0.5f : 1f);
    }

    private void showError(String message) {
        if (message == null) {
            errorView.setVisibility(View.GONE);
        } else {
            errorView.setText(message);
            errorView.setVisibility(View.VISIBLE);
        }
    }

    private String messageFor(JamgramApi.ApiException e) {
        switch (e.code == null ? "" : e.code) {
            case "invalid_email":
                return LocaleController.getString(R.string.JamgramLoginErrInvalidEmail);
            case "invalid_code":
                return LocaleController.getString(R.string.JamgramLoginErrCode);
            case "invalid_password":
                return LocaleController.getString(R.string.JamgramLoginErrPassword);
            case "admin_disabled":
                return LocaleController.getString(R.string.JamgramLoginErrAdminOff);
            case "too_many_requests":
            case "too_many_attempts":
                return LocaleController.getString(R.string.JamgramLoginErrTooMany);
            case "network":
                return LocaleController.getString(R.string.JamgramLoginErrNetwork);
            default:
                return LocaleController.getString(R.string.JamgramLoginErrGeneric);
        }
    }

    private <T> void async(ApiCall<T> call, Result<T> ok) {
        setBusy(true);
        showError(null);
        Utilities.globalQueue.postRunnable(() -> {
            try {
                T value = call.call();
                AndroidUtilities.runOnUIThread(() -> {
                    if (!isFinishing()) {
                        setBusy(false);
                        ok.run(value);
                    }
                });
            } catch (JamgramApi.ApiException e) {
                AndroidUtilities.runOnUIThread(() -> {
                    if (!isFinishing()) {
                        setBusy(false);
                        showError(messageFor(e));
                        if ("too_many_attempts".equals(e.code) && step == STEP_CODE) {
                            showStep(STEP_EMAIL);
                            showError(messageFor(e));
                        }
                    }
                });
            }
        });
    }

    private void onPrimary() {
        if (busy) {
            return;
        }
        if (step == STEP_PASSWORD) {
            signInWithPassword();
        } else if (step == STEP_EMAIL) {
            String value = field1.getText().toString().trim();
            if (!value.contains("@") || value.startsWith("@") || value.endsWith("@")) {
                showError(LocaleController.getString(R.string.JamgramLoginErrInvalidEmail));
                return;
            }
            email = value;
            requestCode(true);
        } else if (step == STEP_CODE) {
            verifyCode();
        } else {
            saveName();
        }
    }

    private void requestCode(boolean advance) {
        JsonObject body = new JsonObject();
        body.addProperty("email", email);
        async(() -> JamgramApi.post("/v1/auth/send-code", body, false), res -> {
            codeLength = res.has("code_length") ? res.get("code_length").getAsInt() : 5;
            if (advance) {
                showStep(STEP_CODE);
            } else {
                resendAvailableAt = System.currentTimeMillis() + RESEND_DELAY_MS;
                resendTicker.run();
            }
        });
    }

    private void resendCode() {
        if (!busy && System.currentTimeMillis() >= resendAvailableAt) {
            requestCode(false);
        }
    }

    private void signInWithPassword() {
        String password = field1.getText().toString();
        if (password.isEmpty()) {
            showError(LocaleController.getString(R.string.JamgramLoginErrPassword));
            return;
        }
        JsonObject body = new JsonObject();
        body.addProperty("password", password);
        body.addProperty("device", "android");
        async(() -> JamgramApi.post("/v1/auth/admin-sign-in", body, false), this::onSignedIn);
    }

    private void onSignedIn(JsonObject res) {
        JsonObject user = res.getAsJsonObject("user");
        JamgramSession.save(res.get("access_token").getAsString(), res.get("refresh_token").getAsString(),
                res.get("expires_in").getAsInt(), user.get("id").getAsLong());
        newAccount = res.get("is_new").getAsBoolean() || user.get("first_name").getAsString().isEmpty();
        if (newAccount) {
            showStep(STEP_NAME);
        } else {
            finishLogin(user, false);
        }
    }

    private void verifyCode() {
        String code = field1.getText().toString().trim();
        if (code.length() != codeLength) {
            showError(LocaleController.getString(R.string.JamgramLoginErrCode));
            return;
        }
        JsonObject body = new JsonObject();
        body.addProperty("email", email);
        body.addProperty("code", code);
        body.addProperty("device", "android");
        async(() -> JamgramApi.post("/v1/auth/sign-in", body, false), this::onSignedIn);
    }

    private void saveName() {
        String first = field1.getText().toString().trim();
        if (first.isEmpty()) {
            showError(LocaleController.getString(R.string.JamgramLoginErrName));
            return;
        }
        JsonObject body = new JsonObject();
        body.addProperty("first_name", first);
        body.addProperty("last_name", field2.getText().toString().trim());
        async(() -> JamgramApi.patch("/v1/me", body, true), user -> finishLogin(user, true));
    }

    /** Sets the account up the way Telegram's own login does after a successful sign-in, then opens the main screen. */
    private void finishLogin(JsonObject userJson, boolean afterSignup) {
        TLRPC.User user = TlConverter.user(userJson, userJson.get("id").getAsLong());
        MessagesController.getInstance(currentAccount).cleanup();
        ConnectionsManager.getInstance(currentAccount).setUserId(user.id);
        UserConfig.getInstance(currentAccount).clearConfig();
        MessagesController.getInstance(currentAccount).cleanup();
        UserConfig.getInstance(currentAccount).syncContacts = false;
        UserConfig.getInstance(currentAccount).setCurrentUser(user);
        UserConfig.getInstance(currentAccount).saveConfig(true);
        MessagesStorage.getInstance(currentAccount).cleanup(true);
        ArrayList<TLRPC.User> users = new ArrayList<>();
        users.add(user);
        MessagesStorage.getInstance(currentAccount).putUsersAndChats(users, null, true, true);
        MessagesController.getInstance(currentAccount).putUser(user, false);
        ContactsController.getInstance(currentAccount).checkAppAccount();
        if (afterSignup) {
            MessagesController.getInstance(currentAccount).putDialogsEndReachedAfterRegistration();
        }
        JamgramRealtime.ensureConnected(currentAccount);

        AndroidUtilities.hideKeyboard(field1);
        MainTabsActivity tabs = new MainTabsActivity();
        Bundle args = new Bundle();
        args.putBoolean("afterSignup", afterSignup);
        tabs.prepareDialogsActivity(args);
        presentFragment(tabs, true);
        NotificationCenter.getInstance(currentAccount).postNotificationName(NotificationCenter.mainUserInfoChanged);
    }

    @Override
    public void onFragmentDestroy() {
        AndroidUtilities.cancelRunOnUIThread(resendTicker);
        super.onFragmentDestroy();
    }
}
