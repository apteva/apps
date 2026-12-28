package ai.apteva.deviceowner;

import android.app.admin.DeviceAdminService;
import android.app.admin.DevicePolicyManager;
import android.content.*;
import android.database.ContentObserver;
import android.os.Handler;
import android.os.Looper;
import android.provider.Settings;

/** Android binds this service for the device owner, including during Direct Boot. */
public final class ConnectionPolicy extends DeviceAdminService {
    private static boolean observing;
    private static boolean applied;
    private final Handler handler = new Handler(Looper.getMainLooper());
    private final Runnable restore = () -> enforce(this);
    private final ContentObserver observer = new ContentObserver(handler) {
        @Override public void onChange(boolean selfChange) {
            // Coalesce writes from Settings while it tears down the USB transport.
            handler.removeCallbacks(restore);
            handler.postDelayed(restore, 250);
        }
    };

    private static SharedPreferences policy(Context c) {
        return c.createDeviceProtectedStorageContext().getSharedPreferences("management", MODE_PRIVATE);
    }

    static synchronized boolean enable(Context c) {
        if (!policy(c).edit().putBoolean("managed_usb", true).commit()) return false;
        enforce(c);
        return ready();
    }

    static synchronized boolean disable(Context c) {
        applied = false;
        return policy(c).edit().remove("managed_usb").commit();
    }

    static synchronized boolean ready() {
        return observing && applied;
    }

    private static synchronized void enforce(Context c) {
        applied = false;
        DevicePolicyManager d = c.getSystemService(DevicePolicyManager.class);
        if (!policy(c).getBoolean("managed_usb", false) || !d.isDeviceOwnerApp(c.getPackageName())) return;
        try {
            // Apps cannot reliably read ADB_ENABLED. Apply the owner policy on
            // change. The runner independently checks the actual shell setting.
            d.setGlobalSetting(new ComponentName(c, Admin.class), Settings.Global.ADB_ENABLED, "1");
            applied = true;
        } catch (RuntimeException denied) {
            // Report missing policy on the next status check.
        }
    }

    @Override public void onCreate() {
        super.onCreate();
        getContentResolver().registerContentObserver(Settings.Global.getUriFor(Settings.Global.ADB_ENABLED),
            false, observer);
        synchronized (ConnectionPolicy.class) {
            observing = true;
            enforce(this);
        }
    }

    @Override public void onDestroy() {
        getContentResolver().unregisterContentObserver(observer);
        handler.removeCallbacks(restore);
        synchronized (ConnectionPolicy.class) { observing = false; }
        super.onDestroy();
    }

    public static final class Boot extends BroadcastReceiver {
        @Override public void onReceive(Context c, Intent i) {
            if (Intent.ACTION_LOCKED_BOOT_COMPLETED.equals(i.getAction()) ||
                Intent.ACTION_BOOT_COMPLETED.equals(i.getAction())) enforce(c);
        }
    }
}
