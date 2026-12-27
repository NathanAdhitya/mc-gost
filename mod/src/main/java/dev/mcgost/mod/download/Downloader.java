package dev.mcgost.mod.download;

import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;

/** Streams a download into a file while hashing it. */
@FunctionalInterface
public interface Downloader {
    DownloadResult download(
            URI source, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException;

    /** Convenience overload for callers that do not need progress updates. */
    default DownloadResult download(URI source, Path destination, long maxBytes, Duration timeout)
            throws IOException {
        return download(source, destination, maxBytes, timeout, DownloadProgress.NONE);
    }
}
