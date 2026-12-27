package dev.mcgost.mod.logging;

/** Last-resort stderr logger that never depends on SLF4J or any other library. */
public final class StderrLog implements ModLog {
    private static final StderrLog INSTANCE = new StderrLog();

    private StderrLog() {}

    static StderrLog instance() {
        return INSTANCE;
    }

    public static void write(String level, String message, Throwable cause) {
        try {
            System.err.println("[" + level + "] " + message);
            if (cause != null) {
                cause.printStackTrace(System.err);
            }
        } catch (Throwable ignored) {
            // Nothing safe remains to do.
        }
    }

    @Override
    public void info(String message) {
        write("INFO", message, null);
    }

    @Override
    public void warn(String message) {
        write("WARN", message, null);
    }

    @Override
    public void warn(String message, Throwable cause) {
        write("WARN", message, cause);
    }

    @Override
    public void error(String message, Throwable cause) {
        write("ERROR", message, cause);
    }
}
