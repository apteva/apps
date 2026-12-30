package ai.apteva.deviceowner;

/** The owner executes this sequence locally, even if the command channel disappears. */
final class WifiRecovery {
    interface Device {
        long now();
        long deadline();
        boolean arm(long deadline);
        boolean setEnabled(boolean enabled);
        void clear();
    }

    static boolean start(Device d, int seconds) {
        if (seconds < 1 || seconds > 60 || d.deadline() != 0) return false;
        long until = d.now() + seconds * 1000L;
        if (!d.arm(until)) return false;
        if (d.now() < until && d.setEnabled(false)) return true;
        restore(d, true);
        return false;
    }

    static void restore(Device d, boolean boot) {
        if (!boot && d.now() < d.deadline()) return;
        if (d.setEnabled(true)) d.clear();
    }
}
