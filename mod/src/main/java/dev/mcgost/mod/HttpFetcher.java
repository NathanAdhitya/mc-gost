package dev.mcgost.mod;

import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;

/** Performs a single HTTP request without following redirects. */
@FunctionalInterface
interface HttpFetcher {
    FetchResponse fetch(URI url, Path destination, long maxBytes, Duration timeout) throws IOException;
}
