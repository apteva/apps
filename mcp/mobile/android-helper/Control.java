package ai.apteva.deviceowner;

import android.accounts.*;
import android.app.KeyguardManager;
import android.app.admin.DevicePolicyManager;
import android.content.*;
import android.os.*;
import android.security.keystore.*;
import android.util.Base64;
import java.security.*;
import java.util.concurrent.TimeUnit;
import javax.crypto.*;
import javax.crypto.spec.GCMParameterSpec;

/** Explicit ordered broadcasts only. Never return account names, tokens or exception messages. */
public final class Control extends BroadcastReceiver {
    private static final String KEY = "reset-v1";
    private static final String[] RULES = {UserManager.DISALLOW_FACTORY_RESET, UserManager.DISALLOW_SAFE_BOOT,
        UserManager.DISALLOW_ADD_USER, UserManager.DISALLOW_ADD_MANAGED_PROFILE};

    @Override public void onReceive(Context c, Intent i) {
        if (!isOrderedBroadcast()) return;
        PendingResult result = goAsync();
        new Thread(() -> {
            String status = "failed";
            try { status = execute(c, i); }
            catch (Exception ignored) { /* closed on permission denial or timeout */ }
            finally {
                result.setResultData("mobile_v1_" + status);
                result.finish();
            }
        }).start();
    }

    private static byte[] token(Context c, boolean create) throws Exception {
        KeyStore store = KeyStore.getInstance("AndroidKeyStore");
        store.load(null);
        // Only ciphertext and its IV are accessible before the first unlock.
        SharedPreferences prefs = c.createDeviceProtectedStorageContext().getSharedPreferences(KEY, Context.MODE_PRIVATE);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        if (create) {
            KeyGenerator gen = KeyGenerator.getInstance("AES", "AndroidKeyStore");
            gen.init(new KeyGenParameterSpec.Builder(KEY, KeyProperties.PURPOSE_ENCRYPT |
                KeyProperties.PURPOSE_DECRYPT).setBlockModes("GCM").setEncryptionPaddings("NoPadding").build());
            cipher.init(Cipher.ENCRYPT_MODE, gen.generateKey());
            byte[] secret = new byte[32];
            new SecureRandom().nextBytes(secret);
            if (!prefs.edit().putString("iv", Base64.encodeToString(cipher.getIV(), Base64.NO_WRAP))
                    .putString("sealed", Base64.encodeToString(cipher.doFinal(secret), Base64.NO_WRAP)).commit())
                throw new IllegalStateException();
            return secret;
        }
        cipher.init(Cipher.DECRYPT_MODE, store.getKey(KEY, null), new GCMParameterSpec(128,
            Base64.decode(prefs.getString("iv", ""), Base64.NO_WRAP)));
        return cipher.doFinal(Base64.decode(prefs.getString("sealed", ""), Base64.NO_WRAP));
    }

    @SuppressWarnings("deprecation")
    private static String execute(Context c, Intent request) throws Exception {
        String op = request.getStringExtra("op");
        DevicePolicyManager d = c.getSystemService(DevicePolicyManager.class);
        ComponentName admin = new ComponentName(c, Admin.class);
        KeyguardManager lock = c.getSystemService(KeyguardManager.class);
        if (!d.isDeviceOwnerApp(c.getPackageName()) || !d.isAdminActive(admin)) return "not_owner";
        boolean unlocked = c.getSystemService(UserManager.class).isUserUnlocked();
        if ("wifi_restore".equals(op)) {
            WifiPolicy.restore(c, false);
            return "ok";
        }
        if (!unlocked && !"status".equals(op) && !"clear_lock".equals(op)) return "locked";
        if ("release".equals(op)) {
            WifiPolicy.release(c);
            if (!ConnectionPolicy.disable(c)) return "failed";
            for (String rule : RULES) d.clearUserRestriction(admin, rule);
            d.clearResetPasswordToken(admin);
            KeyStore store = KeyStore.getInstance("AndroidKeyStore");
            store.load(null);
            store.deleteEntry(KEY);
            c.createDeviceProtectedStorageContext().deleteSharedPreferences(KEY);
            c.deleteSharedPreferences(KEY);
            d.clearDeviceOwnerApp(c.getPackageName());
            return d.isDeviceOwnerApp(c.getPackageName()) ? "failed" : "released";
        }
        if ("prepare".equals(op)) {
            if (lock.isDeviceSecure()) return "locked";
            if (!d.setResetPasswordToken(admin, token(c, true))) return "token_failed";
            // Re-enrollment replaces the old token and removes legacy credential-protected data.
            c.deleteSharedPreferences(KEY);
            for (String rule : RULES) d.addUserRestriction(admin, rule);
            if (!ConnectionPolicy.enable(c)) return "policy_missing";
        }
        if (!ConnectionPolicy.ready()) return "policy_missing";
        if (!d.isResetPasswordTokenActive(admin)) return "inactive";
        for (String rule : RULES) if (!d.getUserRestrictions(admin).getBoolean(rule)) return "policy_missing";
        byte[] secret = token(c, false);
        if ("wifi_off".equals(op)) return WifiPolicy.off(c, request.getIntExtra("seconds", 0)) ? "ok" : "unavailable";
        if ("seed_wifi".equals(op)) return WifiPolicy.seed(c, request.getStringExtra("seed")) ? "ok" : "unavailable";
        if ("seed_pin".equals(op)) {
            if (lock.isDeviceSecure()) return "locked";
            String pin = Integer.toString(10000000 + new SecureRandom().nextInt(90000000));
            return d.resetPasswordWithToken(admin, pin, secret, 0) && lock.isDeviceSecure() ? "ok" : "failed";
        }
        if ("check_locale".equals(op)) {
            String actual = android.content.res.Resources.getSystem().getConfiguration()
                .getLocales().toLanguageTags();
            String stored = android.provider.Settings.System.getString(c.getContentResolver(), "system_locales");
            return actual.equals(stored) ? "ok" : "locale_mismatch";
        }
        if ("clear_clipboard".equals(op)) {
            c.getSystemService(ClipboardManager.class).clearPrimaryClip();
            return "ok";
        }
        if ("clear_lock".equals(op)) {
            if (lock.isDeviceSecure() && !d.resetPasswordWithToken(admin, "", secret, 0)) return "locked";
            return lock.isDeviceSecure() ? "locked" : "ok";
        }
        if ("remove_accounts".equals(op)) {
            AccountManager accounts = AccountManager.get(c);
            Account[] before = accounts.getAccounts();
            if (before.length == 0) return "no_visible_accounts";
            long deadline = SystemClock.elapsedRealtime() + 7000;
            for (Account account : before) {
                long left = deadline - SystemClock.elapsedRealtime();
                if (left <= 0 || !accounts.removeAccount(account, null, null, null)
                    .getResult(left, TimeUnit.MILLISECONDS).getBoolean(AccountManager.KEY_BOOLEAN_RESULT))
                    return "not_removed";
            }
            return accounts.getAccounts().length == 0 ? "ok" : "not_removed";
        }
        return "status".equals(op) || "prepare".equals(op) ? "ready" : "unknown";
    }
}
