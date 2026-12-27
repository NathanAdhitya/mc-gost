package dev.mcgost.mod;

import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.function.BooleanSupplier;

/** Thread-safe capturing logger for tests. */
class TestLog implements ModLog {
    final List<String> infos = new CopyOnWriteArrayList<>();
    final List<String> warns = new CopyOnWriteArrayList<>();
    final List<String> errors = new CopyOnWriteArrayList<>();
    final List<Throwable> causes = new CopyOnWriteArrayList<>();

    @Override
    public void info(String message) {
        infos.add(message);
    }

    @Override
    public void warn(String message) {
        warns.add(message);
    }

    @Override
    public void warn(String message, Throwable cause) {
        warns.add(message);
        causes.add(cause);
    }

    @Override
    public void error(String message, Throwable cause) {
        errors.add(message);
        causes.add(cause);
    }

    boolean awaitInfo(String substring, long timeoutMillis) {
        return await(() -> contains(infos, substring), timeoutMillis);
    }

    boolean awaitWarn(String substring, long timeoutMillis) {
        return await(() -> contains(warns, substring), timeoutMillis);
    }

    boolean awaitError(String substring, long timeoutMillis) {
        return await(() -> contains(errors, substring), timeoutMillis);
    }

    private static boolean contains(List<String> messages, String substring) {
        for (String message : messages) {
            if (message.contains(substring)) {
                return true;
            }
        }
        return false;
    }

    static boolean await(BooleanSupplier condition, long timeoutMillis) {
        long deadline = System.nanoTime() + timeoutMillis * 1_000_000L;
        while (true) {
            if (condition.getAsBoolean()) {
                return true;
            }
            if (System.nanoTime() >= deadline) {
                return condition.getAsBoolean();
            }
            try {
                Thread.sleep(5);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
                return condition.getAsBoolean();
            }
        }
    }
}
