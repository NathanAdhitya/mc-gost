package dev.mcgost.mod;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.PrintStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class LaunchControllerTest {
    @TempDir
    Path tempDir;

    private static LaunchController.ShutdownTimings fastTimings() {
        return new LaunchController.ShutdownTimings(
                Duration.ofMillis(80), Duration.ofMillis(80), Duration.ofMillis(80));
    }

    private static LaunchController controller(
            Path configDir, FakeLaunchDependencies deps, TestLog log, LaunchController.ShutdownTimings timings) {
        return new LaunchController(configDir, log, deps, timings);
    }

    @Test
    void startsDaemonWorkerForwardsOutputAndKeepsStdinOpenUntilCleanShutdown() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = FakeProcess.withOutput("line one\nline two\n", true);
        deps.process = process;
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.start();

        assertTrue(TestLog.await(() -> deps.startCalls == 1, 3000));
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));
        assertTrue(log.awaitInfo("[mc-gost] line one", 3000));
        assertTrue(log.awaitInfo("[mc-gost] line two", 3000));
        assertNotNull(deps.capturedHook);
        assertEquals(1, deps.hookCalls);
        assertEquals(deps.binary, deps.startedBinary);
        assertEquals(deps.config, deps.startedConfig);
        assertFalse(process.stdin.closed(), "stdin must stay open while the child runs");
        assertTrue(process.events.isEmpty());
        assertTrue(process.isAlive(), "child should still be running before shutdown");

        boolean workerDaemon = false;
        for (Thread thread : Thread.getAllStackTraces().keySet()) {
            if (thread.getName().equals("mc-gost-launcher")) {
                assertTrue(thread.isDaemon());
                workerDaemon = true;
            }
        }
        assertTrue(workerDaemon, "launcher worker thread should be alive and daemon");

        deps.capturedHook.run();

        assertTrue(process.stdin.closed());
        assertEquals(List.of("stdin-close"), process.events);
        assertTrue(log.awaitInfo("mc-gost: headless process stopped", 3000));
        assertTrue(log.awaitInfo("mc-gost: headless process exited cleanly", 3000));
        assertFalse(process.isAlive());
    }

    @Test
    void forcedShutdownIsBoundedAndFollowsStdinCloseThenDestroy() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = new FakeProcess(new byte[0], 1, false, false);
        deps.process = process;
        LaunchController controller = controller(
                tempDir,
                deps,
                log,
                new LaunchController.ShutdownTimings(
                        Duration.ofMillis(80), Duration.ofMillis(80), Duration.ofMillis(80)));
        controller.start();
        assertTrue(TestLog.await(() -> deps.startCalls == 1, 3000));
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        long start = System.nanoTime();
        controller.shutdown();
        long elapsedMillis = (System.nanoTime() - start) / 1_000_000L;

        assertTrue(elapsedMillis >= 100, "shutdown skipped bounded waits, took " + elapsedMillis + "ms");
        assertTrue(elapsedMillis < 2000, "shutdown must be bounded, took " + elapsedMillis + "ms");
        assertEquals(List.of("stdin-close", "destroy", "destroy-forcibly"), process.events);
        assertTrue(log.awaitWarn("did not stop after stdin closed", 2000));
        assertTrue(log.awaitWarn("did not stop after destroy", 2000));
        assertTrue(log.awaitWarn("mc-gost: headless process exited with code 1", 2000));
    }

    @Test
    void shutdownAtDeadlineStillDestroysAndForciblyStopsChild() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = new FakeProcess(new byte[0], 1, false, false);
        deps.process = process;
        LaunchController controller = controller(
                tempDir,
                deps,
                log,
                new LaunchController.ShutdownTimings(Duration.ofMillis(60), Duration.ZERO, Duration.ZERO));
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        long start = System.nanoTime();
        controller.shutdown();
        long elapsedMillis = (System.nanoTime() - start) / 1_000_000L;

        assertEquals(List.of("stdin-close", "destroy", "destroy-forcibly"), process.events);
        assertTrue(elapsedMillis < 1000, "shutdown must stay bounded, took " + elapsedMillis + "ms");
        assertTrue(log.awaitWarn("did not stop after stdin closed", 2000));
        assertTrue(log.awaitWarn("did not stop after destroy", 2000));
    }

    @Test
    void interruptedShutdownStillWaitsWithinDeadlineAndRestoresFlag() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = new FakeProcess(new byte[0], 1, false, false);
        deps.process = process;
        LaunchController controller = controller(tempDir, deps, log, fastTimings());
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        long elapsedMillis;
        boolean restored;
        try {
            long start = System.nanoTime();
            Thread.currentThread().interrupt();
            controller.shutdown();
            elapsedMillis = (System.nanoTime() - start) / 1_000_000L;
            restored = Thread.currentThread().isInterrupted();
        } finally {
            Thread.interrupted();
        }

        assertTrue(restored, "shutdown must restore the interrupt flag");
        assertTrue(elapsedMillis >= 100, "interrupted shutdown skipped bounded waits: " + elapsedMillis + "ms");
        assertTrue(elapsedMillis < 1500, "shutdown must stay bounded, took " + elapsedMillis + "ms");
        assertEquals(List.of("stdin-close", "destroy", "destroy-forcibly"), process.events);
        assertTrue(log.awaitWarn("did not stop after stdin closed", 2000));
        assertTrue(log.awaitWarn("did not stop after destroy", 2000));
    }

    @Test
    void shutdownDoesNotInterruptWorkerSupervisingLiveChild() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = FakeProcess.withOutput("", true);
        deps.process = process;
        LaunchController controller = controller(tempDir, deps, log, fastTimings());
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        controller.shutdown();

        assertTrue(log.awaitInfo("mc-gost: headless process stopped", 3000));
        assertTrue(log.awaitInfo("mc-gost: headless process exited cleanly", 3000));
        assertFalse(process.waitInterrupted, "supervising worker must not be interrupted");
        assertEquals(List.of("stdin-close"), process.events);
    }

    @Test
    void workerInterruptWhileSupervisingLeavesChildTrackedForShutdown() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = new FakeProcess(new byte[0], 1, false, false);
        deps.process = process;
        LaunchController controller = controller(tempDir, deps, log, fastTimings());
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        assertTrue(TestLog.await(() -> process.waitThread != null, 3000));
        Thread worker = process.waitThread;
        worker.interrupt();
        assertTrue(log.awaitWarn("launch worker interrupted", 3000));
        assertTrue(process.waitInterrupted);

        controller.shutdown();

        assertEquals(List.of("stdin-close", "destroy", "destroy-forcibly"), process.events);
        assertTrue(log.awaitWarn("did not stop after stdin closed", 2000));
        assertTrue(log.awaitWarn("did not stop after destroy", 2000));
    }

    @Test
    void destroyFallbackRunsWhenStdinCloseIsSlow() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = new FakeProcess(new byte[0], 0, false, true);
        deps.process = process;
        LaunchController controller = controller(
                tempDir,
                deps,
                log,
                new LaunchController.ShutdownTimings(
                        Duration.ofMillis(60), Duration.ofMillis(60), Duration.ofMillis(60)));
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        controller.shutdown();

        assertEquals(List.of("stdin-close", "destroy"), process.events);
        assertTrue(log.awaitInfo("mc-gost: headless process destroyed", 2000));
    }

    @Test
    void defaultShutdownTimingsShareFiveSecondBudget() {
        LaunchController.ShutdownTimings defaults = LaunchController.ShutdownTimings.defaults();
        assertEquals(Duration.ofSeconds(5), defaults.total());
        assertTrue(defaults.total().compareTo(Duration.ofSeconds(5)) <= 0);
        assertTrue(defaults.stdinWait().toMillis() > 0);
        assertTrue(defaults.destroyWait().toMillis() > 0);
        assertTrue(defaults.forceWait().toMillis() > 0);
        assertTrue(defaults.stdinWait().compareTo(Duration.ofSeconds(5)) <= 0);
    }

    @Test
    void enormousShutdownTimingsClampToFiveSecondsAndStillStopChild() throws Exception {
        Duration huge = Duration.ofSeconds(Long.MAX_VALUE);
        LaunchController.ShutdownTimings timings =
                new LaunchController.ShutdownTimings(huge, huge, huge);
        assertEquals(Duration.ofSeconds(5), timings.total());

        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        FakeProcess process = FakeProcess.withOutput("", true);
        deps.process = process;
        LaunchController controller = controller(tempDir, deps, log, timings);
        controller.start();
        assertTrue(log.awaitInfo("mc-gost: headless process started", 3000));

        controller.shutdown();

        assertEquals(List.of("stdin-close"), process.events);
        assertTrue(log.awaitInfo("mc-gost: headless process stopped", 3000));
    }

    @Test
    void disabledConfigDoesNothing() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        deps.config = ModConfig.parse("enabled=false\n");
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.start();

        assertTrue(log.awaitInfo("disabled by config", 3000));
        assertEquals(1, deps.configCalls);
        assertEquals(0, deps.manifestCalls);
        assertEquals(0, deps.installCalls);
        assertEquals(0, deps.startCalls);
        assertEquals(1, deps.hookCalls);
    }

    @Test
    void shutdownHookRegistrationFailureDisablesLaunchBeforeAnyWork() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        AssertionError failure = new AssertionError("hook registration failed");
        deps.hookFailure = failure;
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.start();

        assertTrue(log.awaitError("could not register shutdown hook", 3000));
        assertTrue(log.causes.contains(failure));
        assertEquals(0, deps.configCalls);
        assertEquals(0, deps.startCalls);
    }

    @Test
    void failureAtEachStageIsContainedAndStartsNoProcess() throws Exception {
        for (FailureStage stage : FailureStage.values()) {
            TestLog log = new TestLog();
            FakeLaunchDependencies deps = new FakeLaunchDependencies();
            Throwable failure = switch (stage) {
                case CONFIG -> new IOException("config failed");
                case MANIFEST -> new AssertionError("manifest failed");
                case PLATFORM -> new IllegalStateException("platform failed");
                case CACHE -> new IOException("cache failed");
                case INSTALL -> new IOException("checksum mismatch");
                case START -> new AssertionError("process start failed");
            };
            switch (stage) {
                case CONFIG -> deps.configFailure = failure;
                case MANIFEST -> deps.manifestFailure = failure;
                case PLATFORM -> deps.platformFailure = failure;
                case CACHE -> deps.cacheFailure = failure;
                case INSTALL -> deps.installFailure = failure;
                case START -> deps.startFailure = failure;
            }
            LaunchController controller = controller(tempDir, deps, log, fastTimings());

            controller.start();

            assertTrue(log.awaitError("launch failed", 3000), "stage " + stage);
            assertTrue(log.causes.contains(failure), "stage " + stage);
            if (stage == FailureStage.START) {
                assertEquals(1, deps.startCalls);
            } else {
                assertEquals(0, deps.startCalls, "stage " + stage);
            }
            controller.shutdown();
        }
    }

    private enum FailureStage {
        CONFIG,
        MANIFEST,
        PLATFORM,
        CACHE,
        INSTALL,
        START
    }

    @Test
    void shutdownDuringDownloadInterruptsWorkerAndPreventsChildStart() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        deps.installEntered = new CountDownLatch(1);
        deps.installRelease = new CountDownLatch(1);
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.start();
        assertTrue(deps.installEntered.await(3, TimeUnit.SECONDS));
        assertNotNull(deps.capturedHook);
        deps.capturedHook.run();

        assertTrue(deps.installInterrupted.await(3, TimeUnit.SECONDS), "download worker should be interrupted");
        assertTrue(log.awaitInfo("shutdown requested before launch", 3000));
        assertEquals(0, deps.startCalls);
        deps.installRelease.countDown();
    }

    @Test
    void shutdownBeforeStartPreventsAllWork() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.shutdown();
        controller.start();

        Thread.sleep(100);
        assertEquals(0, deps.hookCalls);
        assertEquals(0, deps.configCalls);
        assertEquals(0, deps.startCalls);
    }

    @Test
    void startIsSingleShot() throws Exception {
        TestLog log = new TestLog();
        FakeLaunchDependencies deps = new FakeLaunchDependencies();
        deps.config = ModConfig.parse("enabled=false\n");
        LaunchController controller = controller(tempDir, deps, log, fastTimings());

        controller.start();
        assertTrue(log.awaitInfo("disabled by config", 3000));
        controller.start();
        assertTrue(log.awaitInfo("launcher already started", 3000));
        assertEquals(1, deps.hookCalls);
        assertEquals(1, deps.configCalls);
    }

    @Test
    void outputPumpForwardsBoundedLinesAndSwallowsStreamErrors() {
        TestLog log = new TestLog();
        String longLine = "x".repeat(OutputPump.MAX_LINE_BYTES + 10);
        byte[] input = ("first\r\n" + longLine + "\nlast without newline").getBytes(StandardCharsets.UTF_8);

        OutputPump.pump(new ByteArrayInputStream(input), log);

        assertEquals(3, log.infos.size());
        assertEquals("[mc-gost] first", log.infos.get(0));
        assertEquals(
                "[mc-gost] " + "x".repeat(OutputPump.MAX_LINE_BYTES) + " [truncated]", log.infos.get(1));
        assertEquals("[mc-gost] last without newline", log.infos.get(2));

        TestLog errorLog = new TestLog();
        InputStream failing = new InputStream() {
            @Override
            public int read() throws IOException {
                throw new IOException("stream broke");
            }
        };
        OutputPump.pump(failing, errorLog);
        assertTrue(errorLog.warns.stream().anyMatch(message -> message.contains("output stream ended")));
        assertTrue(errorLog.causes.stream().anyMatch(cause -> cause instanceof IOException));
    }

    @Test
    void outputPumpFallsBackToStderrIfLoggingFails() {
        PrintStream originalErr = System.err;
        ByteArrayOutputStream captured = new ByteArrayOutputStream();
        try {
            System.setErr(new PrintStream(captured, true, StandardCharsets.UTF_8));
            OutputPump.pump(new ByteArrayInputStream("hello\n".getBytes(StandardCharsets.UTF_8)), new TestLog() {
                @Override
                public void info(String message) {
                    throw new IllegalStateException("logger broke");
                }
            });
        } finally {
            System.setErr(originalErr);
        }
        assertTrue(captured.toString(StandardCharsets.UTF_8).contains("[mc-gost] hello"));
    }
}
