package dev.mcgost.mod.launch;

import dev.mcgost.mod.config.MissingBinaryAction;
import dev.mcgost.mod.config.ModConfig;
import dev.mcgost.mod.download.ReleaseDownloader;
import dev.mcgost.mod.install.BinaryInstaller;
import dev.mcgost.mod.logging.ModLog;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.CachePaths;
import dev.mcgost.mod.release.TargetPlatform;
import java.io.IOException;
import java.io.InputStream;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Objects;
import java.util.concurrent.TimeUnit;

/**
 * Owns the single background launch attempt and the child shutdown sequence.
 * Failures are logged and disable the launch for this session; nothing is
 * retried and no Throwable escapes the worker or shutdown hook.
 */
public final class LaunchController {
    private static final Duration MAX_SHUTDOWN_BUDGET = Duration.ofSeconds(5);
    private static final long MAX_SHUTDOWN_BUDGET_NANOS = MAX_SHUTDOWN_BUDGET.toNanos();

    public record ShutdownTimings(Duration stdinWait, Duration destroyWait, Duration forceWait) {
        public ShutdownTimings {
            requireDuration(stdinWait, "stdinWait");
            requireDuration(destroyWait, "destroyWait");
            requireDuration(forceWait, "forceWait");
        }

        public static ShutdownTimings defaults() {
            return new ShutdownTimings(Duration.ofSeconds(4), Duration.ofMillis(500), Duration.ofMillis(500));
        }

        /** Overall budget shared by all shutdown stages, safely clamped to 5 seconds. */
        public Duration total() {
            try {
                Duration sum = stdinWait.plus(destroyWait).plus(forceWait);
                return sum.compareTo(MAX_SHUTDOWN_BUDGET) > 0 ? MAX_SHUTDOWN_BUDGET : sum;
            } catch (ArithmeticException e) {
                return MAX_SHUTDOWN_BUDGET;
            }
        }

        private static void requireDuration(Duration duration, String name) {
            if (duration == null || duration.isNegative()) {
                throw new IllegalArgumentException(name + " must be non-negative");
            }
        }
    }

    /** Injectable stage boundary for fail-closed tests. */
    public interface Dependencies {
        ModConfig loadConfig(Path configDir) throws Exception;

        BuildManifest loadManifest() throws Exception;

        TargetPlatform detectPlatform() throws Exception;

        Path cacheDir() throws Exception;

        BinaryInstaller.CacheInspection inspectBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir)
                throws Exception;

        Path installBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir) throws Exception;

        void logMissingBinaryNotice(MissingBinaryNotice notice) throws Exception;

        Process startChild(Path binary, ModConfig config) throws Exception;

        void registerShutdownHook(Runnable hook) throws Exception;
    }

    private final Path configDir;
    private final ModLog log;
    private final Dependencies dependencies;
    private final ShutdownTimings timings;
    private final Object lock = new Object();

    private boolean started;
    private boolean shuttingDown;
    private Process process;
    private Thread worker;

    public LaunchController(Path configDir, ModLog log, Dependencies dependencies, ShutdownTimings timings) {
        this.configDir = Objects.requireNonNull(configDir, "configDir");
        this.log = Objects.requireNonNull(log, "log");
        this.dependencies = Objects.requireNonNull(dependencies, "dependencies");
        this.timings = Objects.requireNonNull(timings, "timings");
    }

    public static LaunchController createDefault(Path configDir, ModLog log) {
        return new LaunchController(configDir, log, defaultDependencies(log), ShutdownTimings.defaults());
    }

    private static Dependencies defaultDependencies(ModLog log) {
        return new Dependencies() {
            @Override
            public ModConfig loadConfig(Path configDir) throws Exception {
                return ModConfig.loadOrCreate(configDir);
            }

            @Override
            public BuildManifest loadManifest() throws Exception {
                return BuildManifest.loadDefault();
            }

            @Override
            public TargetPlatform detectPlatform() throws Exception {
                return TargetPlatform.current();
            }

            @Override
            public Path cacheDir() throws Exception {
                return CachePaths.userCacheDir();
            }

            @Override
            public BinaryInstaller.CacheInspection inspectBinary(
                    BuildManifest manifest, TargetPlatform platform, Path cacheDir) throws Exception {
                return installer().inspect(manifest, platform, cacheDir);
            }

            @Override
            public Path installBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir)
                    throws Exception {
                return installer().install(manifest, platform, cacheDir);
            }

            // Construct the downloader on the background launch thread, not
            // while Minecraft is still loading mods on the game thread.
            private BinaryInstaller installer() {
                return new BinaryInstaller(ReleaseDownloader.createDefault(), log);
            }

            @Override
            public void logMissingBinaryNotice(MissingBinaryNotice notice) throws Exception {
                notice.logRepeated(log);
            }

            @Override
            public Process startChild(Path binary, ModConfig config) throws Exception {
                ProcessBuilder builder = new ProcessBuilder(config.commandLine(binary));
                builder.redirectErrorStream(true);
                return builder.start();
            }

            @Override
            public void registerShutdownHook(Runnable hook) throws Exception {
                Runtime.getRuntime().addShutdownHook(new Thread(hook, "mc-gost-shutdown"));
            }
        };
    }

    /** Registers the shutdown hook and starts the daemon worker thread. */
    public void start() {
        try {
            synchronized (lock) {
                if (started) {
                    log.infoSafely("mc-gost: launcher already started");
                    return;
                }
                if (shuttingDown) {
                    return;
                }
                started = true;
            }
            try {
                dependencies.registerShutdownHook(this::shutdown);
            } catch (Throwable t) {
                synchronized (lock) {
                    shuttingDown = true;
                }
                log.errorSafely("mc-gost: could not register shutdown hook; launch disabled", t);
                return;
            }
            Thread newWorker = new Thread(this::runWorker, "mc-gost-launcher");
            newWorker.setDaemon(true);
            synchronized (lock) {
                if (shuttingDown) {
                    return;
                }
                worker = newWorker;
                try {
                    newWorker.start();
                } catch (Throwable t) {
                    worker = null;
                    log.errorSafely("mc-gost: could not start launcher thread; launch disabled", t);
                }
            }
        } catch (Throwable t) {
            log.errorSafely("mc-gost: launcher failed to start; launch disabled", t);
        }
    }

    private void runWorker() {
        try {
            runWorkerStages();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            if (isShuttingDown()) {
                log.infoSafely("mc-gost: shutdown requested before launch");
            } else {
                log.warnSafely("mc-gost: launch worker interrupted");
            }
        } catch (Throwable t) {
            if (isShuttingDown()) {
                log.infoSafely("mc-gost: shutdown requested before launch");
            } else {
                log.errorSafely("mc-gost: launch failed; proxy disabled for this session", t);
            }
        } finally {
            synchronized (lock) {
                if (worker == Thread.currentThread()) {
                    worker = null;
                }
            }
        }
    }

    private void runWorkerStages() throws Exception {
        if (isShuttingDown()) {
            return;
        }
        ModConfig config = Objects.requireNonNull(
                dependencies.loadConfig(configDir), "config loader returned no config");
        if (!config.enabled()) {
            log.infoSafely("mc-gost: disabled by config (" + ModConfig.FILE_NAME + ")");
            return;
        }
        if (isShuttingDown()) {
            return;
        }
        BuildManifest manifest = Objects.requireNonNull(
                dependencies.loadManifest(), "manifest loader returned no manifest");
        TargetPlatform platform = Objects.requireNonNull(
                dependencies.detectPlatform(), "platform detector returned no platform");
        if (isShuttingDown()) {
            return;
        }
        Path cacheRoot = Objects.requireNonNull(dependencies.cacheDir(), "cache directory is not set");
        Path binary;
        if (config.missingBinary() == MissingBinaryAction.ALLOW) {
            binary = Objects.requireNonNull(
                    dependencies.installBinary(manifest, platform, cacheRoot), "installer returned no binary path");
        } else {
            BinaryInstaller.CacheInspection inspection = Objects.requireNonNull(
                    dependencies.inspectBinary(manifest, platform, cacheRoot), "binary inspector returned no result");
            if (inspection.valid()) {
                binary = inspection.target();
                log.infoSafely("mc-gost: using cached headless binary at " + binary + " (SHA-256 verified)");
            } else if (config.missingBinary() == MissingBinaryAction.DENY) {
                log.infoSafely("mc-gost: headless binary unavailable and missingBinary=deny; skipping launch");
                return;
            } else {
                if (isShuttingDown()) {
                    log.infoSafely("mc-gost: shutdown requested before launch");
                    return;
                }
                MissingBinaryNotice notice = new MissingBinaryNotice(
                        manifest, platform, inspection, configDir.resolve(ModConfig.FILE_NAME));
                dependencies.logMissingBinaryNotice(notice);
                return;
            }
        }
        if (isShuttingDown()) {
            log.infoSafely("mc-gost: shutdown requested before launch");
            return;
        }

        Process child;
        synchronized (lock) {
            if (shuttingDown) {
                log.infoSafely("mc-gost: shutdown requested before launch");
                return;
            }
            child = Objects.requireNonNull(
                    dependencies.startChild(binary, config), "process launcher returned no process");
            process = child;
            try {
                startOutputPump(child);
            } catch (Throwable t) {
                process = null;
                try {
                    child.destroyForcibly();
                } catch (Throwable ignored) {
                    // Process startup failure is already being reported.
                }
                throw new IOException("could not start output pump", t);
            }
            log.infoSafely("mc-gost: headless process started");
        }

        int exitCode;
        boolean completed = false;
        try {
            exitCode = child.waitFor();
            completed = true;
        } finally {
            boolean alive = true;
            try {
                alive = child.isAlive();
            } catch (Throwable ignored) {
                // Treat an unknown state as alive so shutdown can still find it.
            }
            synchronized (lock) {
                if (process == child && (completed || !alive)) {
                    process = null;
                }
            }
        }
        if (exitCode == 0) {
            log.infoSafely("mc-gost: headless process exited cleanly");
        } else {
            log.warnSafely("mc-gost: headless process exited with code " + exitCode);
        }
    }

    private void startOutputPump(Process child) {
        InputStream output = child.getInputStream();
        Thread pump = new Thread(() -> OutputPump.pump(output, log), "mc-gost-output");
        pump.setDaemon(true);
        pump.start();
    }

    /** Called by the JVM shutdown hook and directly in tests. */
    public void shutdown() {
        try {
            Process child;
            Thread workerToInterrupt = null;
            synchronized (lock) {
                if (shuttingDown) {
                    return;
                }
                shuttingDown = true;
                child = process;
                if (child == null && worker != null && worker.isAlive()) {
                    workerToInterrupt = worker;
                }
            }
            if (workerToInterrupt != null) {
                workerToInterrupt.interrupt();
            }
            if (child == null) {
                return;
            }
            stopChild(child);
        } catch (Throwable t) {
            log.errorSafely("mc-gost: shutdown failed", t);
        }
    }

    private void stopChild(Process child) {
        long totalBudgetNanos = Math.min(toBudgetNanos(timings.total()), MAX_SHUTDOWN_BUDGET_NANOS);
        long deadlineNanos = System.nanoTime() + totalBudgetNanos;
        boolean[] interrupted = {false};
        try {
            log.infoSafely("mc-gost: stopping headless process");
            try {
                child.getOutputStream().close();
            } catch (Throwable t) {
                log.warnSafely("mc-gost: failed to close headless stdin", t);
            }
            long stdinBudget = Math.min(toBudgetNanos(timings.stdinWait()), remainingNanos(deadlineNanos));
            if (waitForExit(child, stdinBudget, interrupted)) {
                log.infoSafely("mc-gost: headless process stopped");
                return;
            }
            log.warnSafely("mc-gost: headless process did not stop after stdin closed; destroying");
            try {
                child.destroy();
            } catch (Throwable t) {
                log.warnSafely("mc-gost: failed to destroy headless process", t);
            }
            long destroyBudget = Math.min(toBudgetNanos(timings.destroyWait()), remainingNanos(deadlineNanos));
            if (waitForExit(child, destroyBudget, interrupted)) {
                log.infoSafely("mc-gost: headless process destroyed");
                return;
            }
            log.warnSafely("mc-gost: headless process did not stop after destroy; forcing termination");
            try {
                child.destroyForcibly();
            } catch (Throwable t) {
                log.warnSafely("mc-gost: failed to forcibly destroy headless process", t);
            }
            long forceBudget = Math.min(toBudgetNanos(timings.forceWait()), remainingNanos(deadlineNanos));
            if (waitForExit(child, forceBudget, interrupted)) {
                log.infoSafely("mc-gost: headless process forcibly stopped");
            } else {
                log.warnSafely("mc-gost: headless process still running after forced termination");
            }
        } finally {
            if (interrupted[0]) {
                Thread.currentThread().interrupt();
            }
        }
    }

    private boolean waitForExit(Process child, long timeoutNanos, boolean[] interrupted) {
        long deadlineNanos = System.nanoTime() + Math.max(0L, timeoutNanos);
        while (true) {
            if (Thread.interrupted()) {
                interrupted[0] = true;
            }
            long remainingNanos = deadlineNanos - System.nanoTime();
            if (remainingNanos <= 0L) {
                try {
                    return !child.isAlive();
                } catch (Throwable t) {
                    log.warnSafely("mc-gost: failed while waiting for headless process", t);
                    return false;
                }
            }
            try {
                return child.waitFor(remainingNanos, TimeUnit.NANOSECONDS);
            } catch (InterruptedException e) {
                interrupted[0] = true;
                // Keep waiting within the bounded deadline; restore the flag at the end.
            } catch (Throwable t) {
                log.warnSafely("mc-gost: failed while waiting for headless process", t);
                return false;
            }
        }
    }

    private static long remainingNanos(long deadlineNanos) {
        return Math.max(0L, deadlineNanos - System.nanoTime());
    }

    private static long toBudgetNanos(Duration duration) {
        try {
            return Math.max(0L, duration.toNanos());
        } catch (ArithmeticException e) {
            return Long.MAX_VALUE;
        }
    }

    private boolean isShuttingDown() {
        synchronized (lock) {
            return shuttingDown;
        }
    }
}
