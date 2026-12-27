package dev.mcgost.mod.download;

import dev.mcgost.mod.logging.ModLog;
import java.util.Locale;
import java.util.Objects;
import java.util.function.LongSupplier;

/**
 * Logs download progress every 10 seconds or every 10% of the declared total,
 * whichever comes first. If the total is unknown, only the time threshold
 * applies.
 */
public final class DownloadProgressReporter implements DownloadProgress {
    static final long REPORT_INTERVAL_NANOS = 10_000_000_000L;
    static final long PERCENT_STEP = 10L;

    private final ModLog log;
    private final LongSupplier nanoTime;

    private long lastReportNanos;
    private long nextPercent = PERCENT_STEP;
    private long totalBytes = -1L;

    public DownloadProgressReporter(ModLog log) {
        this(log, System::nanoTime);
    }

    DownloadProgressReporter(ModLog log, LongSupplier nanoTime) {
        this.log = Objects.requireNonNull(log, "log");
        this.nanoTime = Objects.requireNonNull(nanoTime, "nanoTime");
        this.lastReportNanos = nanoTime.getAsLong();
    }

    @Override
    public void update(long downloadedBytes, long totalBytes) {
        long downloaded = Math.max(0L, downloadedBytes);
        long now = nanoTime.getAsLong();
        if (this.totalBytes <= 0 && totalBytes > 0) {
            this.totalBytes = totalBytes;
        }

        long percent = percent(downloaded);
        boolean percentDue = percent >= 0 && percent >= nextPercent;
        boolean timeDue = now - lastReportNanos >= REPORT_INTERVAL_NANOS;
        if (!percentDue && !timeDue) {
            return;
        }
        lastReportNanos = now;
        log.infoSafely(progressMessage(downloaded));
        if (percent >= 0) {
            nextPercent = ((percent / PERCENT_STEP) + 1L) * PERCENT_STEP;
        }
    }

    private long percent(long downloadedBytes) {
        if (totalBytes <= 0) {
            return -1L;
        }
        return Math.min(100L, downloadedBytes * 100L / totalBytes);
    }

    private String progressMessage(long downloadedBytes) {
        if (totalBytes > 0) {
            return "mc-gost: headless binary download progress: " + percent(downloadedBytes)
                    + "% (" + formatBytes(downloadedBytes) + " / " + formatBytes(totalBytes) + ")";
        }
        return "mc-gost: headless binary download progress: "
                + formatBytes(downloadedBytes) + " downloaded";
    }

    private static String formatBytes(long bytes) {
        if (bytes < 1024L) {
            return bytes + " B";
        }
        if (bytes < 1024L * 1024L) {
            return String.format(Locale.ROOT, "%.1f KiB", bytes / 1024.0);
        }
        return String.format(Locale.ROOT, "%.1f MiB", bytes / (1024.0 * 1024.0));
    }
}
