package dev.mcgost.mod.download;

import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;

/** Performs a single HTTP request without following redirects. */
@FunctionalInterface
interface HttpFetcher {
    FetchResponse fetch(URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException;

    /** Convenience overload for callers that do not need progress updates. */
    default FetchResponse fetch(URI url, Path destination, long maxBytes, Duration timeout) throws IOException {
        return fetch(url, destination, maxBytes, timeout, DownloadProgress.NONE);
    }
}
