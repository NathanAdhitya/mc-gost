package dev.mcgost.mod;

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

    private EntrypointGuard() {}

    public static void run(ModLog log, ThrowingAction action) {
        try {
            action.run();
        } catch (Throwable t) {
            if (log != null) {
                log.errorSafely("mc-gost: mod entrypoint failed", t);
            } else {
                StderrLog.write("ERROR", "mc-gost: mod entrypoint failed", t);
            }
        }
    }
}
