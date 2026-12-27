package dev.mcgost.mod.logging;

import org.slf4j.LoggerFactory;

/**
 * Minimal logging abstraction so the launcher core can be tested without a
 * logging backend. Production code uses the SLF4J adapter and callers use the
 * safe wrappers so a failing backend cannot escape into Minecraft.
 */
public interface ModLog {
    static ModLog slf4j() {
        try {
            return new Slf4jModLog(LoggerFactory.getLogger("mc-gost"));
        } catch (Throwable t) {
            StderrLog.write("ERROR", "mc-gost: could not initialize SLF4J logging", t);
            return StderrLog.instance();
        }
    }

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
