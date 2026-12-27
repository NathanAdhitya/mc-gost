package dev.mcgost.mod.launch;

import dev.mcgost.mod.install.BinaryInstaller;
import dev.mcgost.mod.logging.ModLog;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.ManifestException;
import dev.mcgost.mod.release.TargetPlatform;
import java.io.IOException;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Objects;

/**
 * Multi-line console notice for {@link MissingBinaryAction#ASK}. The launcher
 * logs it five times, sixty seconds apart, and never downloads in this mode.
 */
public final class MissingBinaryNotice {
    public static final int DEFAULT_REPEATS = 5;
    public static final Duration DEFAULT_INTERVAL = Duration.ofSeconds(60);

    @FunctionalInterface
    interface Sleeper {
        void sleep(long millis) throws InterruptedException;
    }

    private final String text;
    private final int repeats;
    private final long intervalMillis;
    private final Sleeper sleeper;

    public MissingBinaryNotice(
            BuildManifest manifest,
            TargetPlatform platform,
            BinaryInstaller.CacheInspection inspection,
            Path configFile)
            throws IOException {
        this(manifest, platform, inspection, configFile, DEFAULT_REPEATS, DEFAULT_INTERVAL, Thread::sleep);
    }

    MissingBinaryNotice(
            BuildManifest manifest,
            TargetPlatform platform,
            BinaryInstaller.CacheInspection inspection,
            Path configFile,
            int repeats,
            Duration interval,
            Sleeper sleeper)
            throws IOException {
        this(buildText(manifest, platform, inspection, configFile), repeats, interval, sleeper);
    }

    private MissingBinaryNotice(String text, int repeats, Duration interval, Sleeper sleeper) {
        if (repeats < 1) {
            throw new IllegalArgumentException("repeats must be positive");
        }
        if (interval == null || interval.isNegative()) {
            throw new IllegalArgumentException("interval must be non-negative");
        }
        this.text = Objects.requireNonNull(text, "text");
        this.repeats = repeats;
        this.intervalMillis = interval.toMillis();
        this.sleeper = Objects.requireNonNull(sleeper, "sleeper");
    }

    private static String buildText(
            BuildManifest manifest,
            TargetPlatform platform,
            BinaryInstaller.CacheInspection inspection,
            Path configFile)
            throws IOException {
        Objects.requireNonNull(manifest, "manifest");
        Objects.requireNonNull(platform, "platform");
        Objects.requireNonNull(inspection, "inspection");
        Objects.requireNonNull(configFile, "configFile");
        String expected = manifest.checksum(platform);
        if (expected == null) {
            throw new ManifestException("manifest has no checksum for platform " + platform.key());
        }
        String reason = switch (inspection.state()) {
            case MISSING -> "not found in cache";
            case INVALID -> "failed SHA-256 verification";
            case VALID -> throw new IllegalArgumentException("notice requires a missing or invalid binary");
        };
        String url = manifest.downloadUrl(platform).toString();
        return String.join(
                "\n",
                "mc-gost: ------------------------------------------------------------",
                "mc-gost: headless binary is not available: " + reason,
                "mc-gost: Path: " + inspection.target(),
                "mc-gost: Expected SHA-256: " + expected,
                "mc-gost: Download: " + url,
                "mc-gost: missingBinary=ask; automatic download is disabled.",
                "mc-gost: To allow automatic download, set missingBinary=allow in:",
                "mc-gost:   " + configFile,
                "mc-gost: and restart Minecraft.",
                "mc-gost: Or download the file manually, place it at Path above, and restart Minecraft.",
                "mc-gost: To skip without this notice, set missingBinary=deny.",
                "mc-gost: ------------------------------------------------------------");
    }

    public String text() {
        return text;
    }

    public int repeats() {
        return repeats;
    }

    public long intervalMillis() {
        return intervalMillis;
    }

    /** Logs the block, waiting between sends, and stops if the worker is interrupted. */
    public void logRepeated(ModLog log) throws InterruptedException {
        Objects.requireNonNull(log, "log");
        for (int index = 0; index < repeats; index++) {
            if (index > 0) {
                sleeper.sleep(intervalMillis);
            }
            if (Thread.currentThread().isInterrupted()) {
                throw new InterruptedException("missing-binary notice interrupted");
            }
            log.warnSafely(text);
        }
    }
}
