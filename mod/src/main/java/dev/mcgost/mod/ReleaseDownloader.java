package dev.mcgost.mod;

import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;
import java.util.Objects;
import java.util.regex.Pattern;

/**
 * Handles bounded download redirects. Every URL (initial and redirect hop) is
 * checked by {@link DownloadUrlPolicy}, only HTTPS redirects are followed, and
 * the total deadline is shared across all hops.
 */
public final class ReleaseDownloader implements BinaryDownloader {
    public static final int MAX_REDIRECTS = 3;

    private static final Pattern SHA256_PATTERN = Pattern.compile("[0-9a-f]{64}");

    private final HttpFetcher fetcher;
    private final DownloadUrlPolicy urlPolicy;

    ReleaseDownloader(HttpFetcher fetcher, DownloadUrlPolicy urlPolicy) {
        this.fetcher = Objects.requireNonNull(fetcher, "fetcher");
        this.urlPolicy = Objects.requireNonNull(urlPolicy, "urlPolicy");
    }

    public static ReleaseDownloader createDefault() {
        return new ReleaseDownloader(new JdkHttpFetcher(), DownloadUrlPolicy.githubOnly());
    }

    @Override
    public DownloadResult download(URI source, Path destination, long maxBytes, Duration timeout)
            throws IOException {
        return download(source, destination, maxBytes, timeout, DownloadProgress.NONE);
    }

    @Override
    public DownloadResult download(
            URI source, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException {
        if (source == null || destination == null) {
            throw new IOException("download source and destination are required");
        }
        if (progress == null) {
            throw new IOException("download progress listener is required");
        }
        if (maxBytes <= 0) {
            throw new IOException("download size limit must be positive");
        }
        if (timeout == null || timeout.isZero() || timeout.isNegative()) {
            throw new IOException("download timeout must be positive");
        }
        long deadlineNanos = System.nanoTime() + timeout.toNanos();
        URI current = source;
        int redirects = 0;
        while (true) {
            urlPolicy.validate(current);
            long remainingNanos = deadlineNanos - System.nanoTime();
            if (remainingNanos <= 0) {
                throw new IOException("download timed out");
            }
            FetchResponse response = fetcher.fetch(
                    current, destination, maxBytes, Duration.ofNanos(remainingNanos), progress);
            if (response == null) {
                throw new IOException("download returned no response");
            }
            if (response.statusCode() == 200) {
                if (response.sha256() == null || !SHA256_PATTERN.matcher(response.sha256()).matches()) {
                    throw new IOException("download response did not include a valid SHA-256 digest");
                }
                return new DownloadResult(response.size(), response.sha256());
            }
            if (isRedirect(response.statusCode())) {
                if (redirects >= MAX_REDIRECTS) {
                    throw new IOException("too many download redirects");
                }
                String location = response.location();
                if (location == null || location.isBlank()) {
                    throw new IOException("download redirect is missing a Location header");
                }
                URI next;
                try {
                    next = current.resolve(location.trim());
                } catch (IllegalArgumentException e) {
                    throw new IOException("invalid download redirect location", e);
                }
                redirects++;
                current = next;
                continue;
            }
            throw new IOException("download failed with HTTP status " + response.statusCode());
        }
    }

    private static boolean isRedirect(int status) {
        return status == 301 || status == 302 || status == 303 || status == 307 || status == 308;
    }
}
