package dev.mcgost.mod;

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
    public record ShutdownTimings(Duration stdinWait, Duration destroyWait, Duration forceWait) {
        public ShutdownTimings {
            requireDuration(stdinWait, "stdinWait");
            requireDuration(destroyWait, "destroyWait");
            requireDuration(forceWait, "forceWait");
        }

        public static ShutdownTimings defaults() {
            return new ShutdownTimings(Duration.ofSeconds(5), Duration.ofSeconds(1), Duration.ofSeconds(1));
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

        Path installBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir) throws Exception;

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
            public Path installBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir)
                    throws Exception {
                // Construct the downloader on the background launch thread, not
                // while Minecraft is still loading mods on the game thread.
                BinaryInstaller installer = new BinaryInstaller(ReleaseDownloader.createDefault(), log);
                return installer.install(manifest, platform, cacheDir);
            }

            @Override
            public Process startChild(Path binary, ModConfig config) throws Exception {
                return HeadlessProcess.start(binary, config);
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
            Thread worker = new Thread(this::runWorker, "mc-gost-launcher");
            worker.setDaemon(true);
            synchronized (lock) {
                if (shuttingDown) {
                    return;
                }
                try {
                    worker.start();
                } catch (Throwable t) {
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
            log.warnSafely("mc-gost: launch worker interrupted");
        } catch (Throwable t) {
            log.errorSafely("mc-gost: launch failed; proxy disabled for this session", t);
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
        Path binary = Objects.requireNonNull(
                dependencies.installBinary(manifest, platform, cacheRoot), "installer returned no binary path");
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
        try {
            exitCode = child.waitFor();
        } finally {
            synchronized (lock) {
                if (process == child) {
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
            synchronized (lock) {
                if (shuttingDown) {
                    return;
                }
                shuttingDown = true;
                child = process;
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
        log.infoSafely("mc-gost: stopping headless process");
        try {
            child.getOutputStream().close();
        } catch (Throwable t) {
            log.warnSafely("mc-gost: failed to close headless stdin", t);
        }
        if (waitForExit(child, timings.stdinWait())) {
            log.infoSafely("mc-gost: headless process stopped");
            return;
        }
        log.warnSafely("mc-gost: headless process did not stop after stdin closed; destroying");
        try {
            child.destroy();
        } catch (Throwable t) {
            log.warnSafely("mc-gost: failed to destroy headless process", t);
        }
        if (waitForExit(child, timings.destroyWait())) {
            log.infoSafely("mc-gost: headless process destroyed");
            return;
        }
        log.warnSafely("mc-gost: headless process did not stop after destroy; forcing termination");
        try {
            child.destroyForcibly();
        } catch (Throwable t) {
            log.warnSafely("mc-gost: failed to forcibly destroy headless process", t);
        }
        if (waitForExit(child, timings.forceWait())) {
            log.infoSafely("mc-gost: headless process forcibly stopped");
        } else {
            log.warnSafely("mc-gost: headless process still running after forced termination");
        }
    }

    private boolean waitForExit(Process child, Duration timeout) {
        try {
            return child.waitFor(Math.max(0L, timeout.toMillis()), TimeUnit.MILLISECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            return false;
        } catch (Throwable t) {
            log.warnSafely("mc-gost: failed while waiting for headless process", t);
            return false;
        }
    }

    private boolean isShuttingDown() {
        synchronized (lock) {
            return shuttingDown;
        }
    }
}
