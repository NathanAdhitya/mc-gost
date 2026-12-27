package dev.mcgost.mod.logging;

/**
 * Minimal logging abstraction so the launcher core can be tested without a
 * logging backend. Production code adapts SLF4J in {@link ModLogs}. Callers use
 * the safe wrappers so a failing backend cannot escape into Minecraft.
 */
public interface ModLog {
    void info(String message);

    void warn(String message);

    void warn(String message, Throwable cause);

    void error(String message, Throwable cause);

    default void infoSafely(String message) {
        try {
            info(message);
        } catch (Throwable t) {
            StderrLog.write("INFO", message, t);
        }
    }

    default void warnSafely(String message) {
        try {
            warn(message);
        } catch (Throwable t) {
            StderrLog.write("WARN", message, t);
        }
    }

    default void warnSafely(String message, Throwable cause) {
        try {
            warn(message, cause);
        } catch (Throwable t) {
            StderrLog.write("WARN", message, cause);
        }
    }

    default void errorSafely(String message, Throwable cause) {
        try {
            error(message, cause);
        } catch (Throwable t) {
            StderrLog.write("ERROR", message, cause);
        }
    }
}
