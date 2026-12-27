package dev.mcgost.mod;

import dev.mcgost.mod.logging.ModLog;
import dev.mcgost.mod.testing.TestLog;
import static org.junit.jupiter.api.Assertions.assertDoesNotThrow;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import org.junit.jupiter.api.Test;

class EntrypointGuardTest {
    @Test
    void catchesThrowableAndLogsIt() {
        TestLog log = new TestLog();
        AssertionError failure = new AssertionError("boom");

        assertDoesNotThrow(() -> EntrypointGuard.run(log, () -> {
            throw failure;
        }));

        assertTrue(log.errors.stream().anyMatch(message -> message.contains("entrypoint failed")));
        assertTrue(log.causes.contains(failure));
    }

    @Test
    void catchesCheckedExceptionFromCallback() {
        TestLog log = new TestLog();
        IOException failure = new IOException("loader initialization failed");

        assertDoesNotThrow(() -> EntrypointGuard.run(log, () -> {
            throw failure;
        }));

        assertTrue(log.causes.contains(failure));
    }

    @Test
    void fallsBackToStderrWhenLoggingItselfFails() {
        PrintStream originalErr = System.err;
        ByteArrayOutputStream captured = new ByteArrayOutputStream();
        ModLog throwingLog = new ModLog() {
            @Override
            public void info(String message) {}

            @Override
            public void warn(String message) {}

            @Override
            public void warn(String message, Throwable cause) {}

            @Override
            public void error(String message, Throwable cause) {
                throw new IllegalStateException("logging backend failed");
            }
        };
        try {
            System.setErr(new PrintStream(captured, true, StandardCharsets.UTF_8));
            assertDoesNotThrow(() -> EntrypointGuard.run(throwingLog, () -> {
                throw new AssertionError("original failure");
            }));
        } finally {
            System.setErr(originalErr);
        }
        String stderr = captured.toString(StandardCharsets.UTF_8);
        assertTrue(stderr.contains("entrypoint failed"));
        assertTrue(stderr.contains("original failure"));
    }
}
