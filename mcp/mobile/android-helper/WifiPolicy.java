package ai.apteva.deviceowner;

import android.app.*;
import android.content.*;
import android.net.wifi.*;
import android.os.*;
import java.util.UUID;

/** Recovery needs neither a runner nor an unlocked user. */
@SuppressWarnings("deprecation")
public final class WifiPolicy extends BroadcastReceiver {
    private static final String RESTORE = "ai.apteva.deviceowner.RESTORE_WIFI";

    private static final class Phone implements WifiRecovery.Device {
        final Context app;
        final SharedPreferences prefs;
        final AlarmManager alarms;
        final WifiManager wifi;
        Phone(Context c) {
            app = c.getApplicationContext();
            prefs = app.createDeviceProtectedStorageContext().getSharedPreferences("wifi", Context.MODE_PRIVATE);
            alarms = app.getSystemService(AlarmManager.class);
            wifi = app.getSystemService(WifiManager.class);
        }
        PendingIntent alarm() {
            return PendingIntent.getBroadcast(app, 0, new Intent(app, WifiPolicy.class).setAction(RESTORE),
                    PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT);
        }
        public long now() { return SystemClock.elapsedRealtime(); }
        public long deadline() { return prefs.getLong("until", 0); }
        public boolean arm(long until) {
            if (!wifi.isWifiEnabled() || (Build.VERSION.SDK_INT >= 31 && !alarms.canScheduleExactAlarms()))
                return false;
            alarms.setExactAndAllowWhileIdle(AlarmManager.ELAPSED_REALTIME_WAKEUP, until, alarm());
            if (!prefs.edit().putLong("until", until).commit()) return false;
            // Supplement the wakeup alarm while the device-owner process lives.
            new Handler(Looper.getMainLooper()).postDelayed(() -> restore(app, false), Math.max(0, until - now()));
            return true;
        }
        public boolean setEnabled(boolean enabled) {
            return wifi.isWifiEnabled() == enabled || wifi.setWifiEnabled(enabled);
        }
        public void clear() {
            if (deadline() != 0) prefs.edit().remove("until").commit();
        }
    }

    static synchronized void release(Context c) {
        Phone phone = new Phone(c);
        if (phone.deadline() != 0) WifiRecovery.restore(phone, true);
        phone.alarms.cancel(phone.alarm());
        phone.clear();
    }
    static synchronized boolean off(Context c, int seconds) {
        return WifiRecovery.start(new Phone(c), seconds);
    }
    static synchronized void restore(Context c, boolean boot) {
        if (!ConnectionPolicy.managed(c)) return;
        try {
            WifiRecovery.restore(new Phone(c), boot);
        } catch (SecurityException ignored) { /* health reports persistent loss */ }
    }
    @Override public void onReceive(Context c, Intent i) {
        if (RESTORE.equals(i.getAction())) restore(c, false);
    }
    static boolean seed(Context c, String name) {
        if (name == null || !name.matches("mobile_[a-f0-9]{16}")) return false;
        WifiConfiguration w = new WifiConfiguration();
        w.SSID = "\"" + name + "\"";
        w.preSharedKey = "\"" + UUID.randomUUID().toString() + "\"";
        w.allowedKeyManagement.set(WifiConfiguration.KeyMgmt.WPA_PSK);
        return c.getSystemService(WifiManager.class).addNetwork(w) >= 0;
    }
}
