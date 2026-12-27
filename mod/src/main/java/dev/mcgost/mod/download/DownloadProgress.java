package dev.mcgost.mod.download;

/**
 * Receives cumulative download progress. {@code totalBytes} is {@code -1} when
 * the response does not declare a Content-Length.
 */
@FunctionalInterface
public interface DownloadProgress {
    DownloadProgress NONE = (downloadedBytes, totalBytes) -> {};

    void update(long downloadedBytes, long totalBytes);
}
