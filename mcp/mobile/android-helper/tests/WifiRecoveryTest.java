package ai.apteva.deviceowner;

public final class WifiRecoveryTest implements WifiRecovery.Device {
    long clock, persisted;
    boolean enabled = true, available = true;
    public long now() { return clock; }
    public long deadline() { return persisted; }
    public boolean arm(long until) {
        if (!available) return false;
        persisted = until;
        return true;
    }
    public boolean setEnabled(boolean on) {
        if (!on && persisted <= clock) throw new AssertionError("disabled before arming");
        enabled = on;
        return true;
    }
    public void clear() { persisted = 0; }

    public static void main(String[] args) {
        WifiRecoveryTest phone = new WifiRecoveryTest();
        phone.available = false;
        if (WifiRecovery.start(phone, 5) || !phone.enabled) throw new AssertionError("missing alarm");
        phone.available = true;
        if (WifiRecovery.start(phone, 61) || !WifiRecovery.start(phone, 5) || phone.enabled)
            throw new AssertionError("duration");
        // Lose the runner and process. The alarm recreates the receiver from
        // persisted device state alone. An early health check must not undo the drill.
        WifiRecoveryTest receiver = new WifiRecoveryTest();
        receiver.persisted = phone.persisted;
        receiver.enabled = false;
        receiver.clock = 4999;
        WifiRecovery.restore(receiver, false);
        if (receiver.enabled) throw new AssertionError("early recovery");
        receiver.clock = 5000;
        WifiRecovery.restore(receiver, false);
        if (!receiver.enabled || receiver.persisted != 0) throw new AssertionError("alarm missed");
        WifiRecovery.restore(phone, true);
        if (!phone.enabled || phone.persisted != 0) throw new AssertionError("boot recovery");
    }
}
