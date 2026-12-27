package dev.mcgost.mod;

import dev.mcgost.mod.logging.ModLog;
import dev.mcgost.mod.logging.ModLogs;
import dev.mcgost.mod.logging.StderrLog;

/**
 * Guard for mod-loader callbacks. Any Throwable is caught and logged, with a
 * stderr fallback if logging fails, so an error can never escape into Minecraft
 * or the loader.
 */
public final class EntrypointGuard {
    @FunctionalInterface
    public interface ThrowingAction {
        void run() throws Throwable;
    }

    @FunctionalInterface
    public interface LogSupplier {
        ModLog get() throws Throwable;
    }

    private EntrypointGuard() {}

    /** Acquires the default SLF4J logger inside the guard, then runs the action. */
    public static void run(ThrowingAction action) {
        run(ModLogs::slf4j, action);
    }

    /** Acquires the logger through a supplier inside the guard, then runs the action. */
    public static void run(LogSupplier logSupplier, ThrowingAction action) {
        ModLog log = null;
        try {
            if (logSupplier != null) {
                log = logSupplier.get();
            }
            action.run();
        } catch (Throwable t) {
            report(log, t);
        }
    }

    /** Runs an action with an already-created logger, typically in tests. */
    public static void run(ModLog log, ThrowingAction action) {
        try {
            action.run();
        } catch (Throwable t) {
            report(log, t);
        }
    }

    private static void report(ModLog log, Throwable t) {
        if (log != null) {
            log.errorSafely("mc-gost: mod entrypoint failed", t);
        } else {
            StderrLog.write("ERROR", "mc-gost: mod entrypoint failed", t);
        }
    }
}
