package dev.mcgost.mod;

import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;

/** Streams a download into a file while hashing it. */
@FunctionalInterface
public interface BinaryDownloader {
    DownloadResult download(URI source, Path destination, long maxBytes, Duration timeout) throws IOException;
}
