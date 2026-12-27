package dev.mcgost.mod.download;

import dev.mcgost.mod.util.Sha256;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.SocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.security.DigestOutputStream;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.List;
import java.util.Locale;
import java.util.Objects;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Downloads release assets from pinned GitHub URLs. Every URL (initial and
 * redirect hop) is validated, only HTTPS redirects are followed, and the total
 * deadline is shared across all hops and body streaming.
 */
public final class ReleaseDownloader implements Downloader {
    public static final int MAX_REDIRECTS = 3;

    @FunctionalInterface
    interface Fetcher {
        Response fetch(URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
                throws IOException;
    }

    record Response(int statusCode, String location, long size, String sha256) {}

    private static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(10);
    private static final int BUFFER_SIZE = 8 * 1024;
    private static final ScheduledExecutorService TIMER = Executors.newSingleThreadScheduledExecutor(runnable -> {
        Thread thread = new Thread(runnable, "mc-gost-download-timer");
        thread.setDaemon(true);
        return thread;
    });

    private final HttpClient client;
    private final Fetcher fetcher;

    private ReleaseDownloader(HttpClient client) {
        this.client = client;
        this.fetcher = this::fetchOnce;
    }

    ReleaseDownloader(Fetcher fetcher) {
        this.client = null;
        this.fetcher = Objects.requireNonNull(fetcher, "fetcher");
    }

    public static ReleaseDownloader createDefault() {
        HttpClient client = HttpClient.newBuilder()
                .connectTimeout(CONNECT_TIMEOUT)
                .followRedirects(HttpClient.Redirect.NEVER)
                .proxy(new NoProxySelector())
                .build();
        return new ReleaseDownloader(client);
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
            validateUrl(current);
            long remainingNanos = deadlineNanos - System.nanoTime();
            if (remainingNanos <= 0) {
                throw new IOException("download timed out");
            }
            Response response = fetcher.fetch(
                    current, destination, maxBytes, Duration.ofNanos(remainingNanos), progress);
            if (response == null) {
                throw new IOException("download returned no response");
            }
            if (response.statusCode() == 200) {
                if (!Sha256.isValidHex(response.sha256())) {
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

    /**
     * Performs one HTTP request without following redirects. Download hosts are
     * restricted to HTTPS GitHub release infrastructure at every hop.
     */
    Response fetchOnce(
            URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException {
        require(progress != null, "download progress listener is required");
        require(
                timeout != null && !timeout.isZero() && !timeout.isNegative(),
                "download timeout must be positive");
        require(url != null, "download URL is required");
        require(destination != null, "download destination is required");
        require(maxBytes > 0, "download size limit must be positive");

        HttpRequest request;
        try {
            request = HttpRequest.newBuilder(url)
                    .timeout(timeout)
                    .header("Accept", "application/octet-stream")
                    .header("User-Agent", "mc-gost-mod")
                    .GET()
                    .build();
        } catch (IllegalArgumentException e) {
            throw new IOException("invalid download URL", e);
        }

        long deadlineNanos = System.nanoTime() + timeout.toNanos();
        HttpResponse<InputStream> response;
        try {
            response = client.send(request, HttpResponse.BodyHandlers.ofInputStream());
        } catch (HttpTimeoutException e) {
            throw new IOException("download timed out", e);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw new IOException("download interrupted", e);
        } catch (IllegalArgumentException e) {
            throw new IOException("invalid download URL", e);
        }

        int status = response.statusCode();
        try (InputStream body = response.body()) {
            if (status != 200) {
                String location = response.headers().firstValue("Location").orElse(null);
                return new Response(status, location, 0, null);
            }
            long contentLength = response.headers().firstValueAsLong("Content-Length").orElse(-1L);
            if (contentLength > maxBytes) {
                throw new IOException("download exceeds maximum size of " + maxBytes + " bytes");
            }
            long remainingNanos = deadlineNanos - System.nanoTime();
            if (remainingNanos <= 0) {
                throw new IOException("download timed out");
            }

            AtomicBoolean timedOut = new AtomicBoolean();
            ScheduledFuture<?> killer = TIMER.schedule(() -> {
                timedOut.set(true);
                closeQuietly(body);
            }, remainingNanos, TimeUnit.NANOSECONDS);
            try {
                return streamBody(body, destination, maxBytes, contentLength, progress);
            } catch (IOException e) {
                if (timedOut.get() || e instanceof HttpTimeoutException) {
                    throw new IOException("download timed out", e);
                }
                if (Thread.currentThread().isInterrupted()) {
                    throw new IOException("download interrupted", e);
                }
                throw e;
            } finally {
                killer.cancel(false);
            }
        }
    }

    static void validateUrl(URI uri) throws IOException {
        if (uri == null || !uri.isAbsolute()) {
            throw new IOException("download URL must be absolute");
        }
        if (!"https".equalsIgnoreCase(uri.getScheme())) {
            throw new IOException("download URL must use HTTPS");
        }
        if (uri.getRawUserInfo() != null) {
            throw new IOException("download URL must not contain user info");
        }
        int port = uri.getPort();
        if (port != -1 && port != 443) {
            throw new IOException("download URL must use port 443");
        }
        if (uri.getRawFragment() != null) {
            throw new IOException("download URL must not contain a fragment");
        }
        String host = uri.getHost();
        if (host == null || host.isBlank()) {
            throw new IOException("download URL is missing a host");
        }
        String normalized = host.toLowerCase(Locale.ROOT);
        boolean allowed = normalized.equals("github.com")
                || (normalized.endsWith(".githubusercontent.com")
                        && normalized.length() > ".githubusercontent.com".length());
        if (!allowed) {
            throw new IOException("download host is not an allowed GitHub host: " + host);
        }
    }

    private static Response streamBody(
            InputStream body,
            Path destination,
            long maxBytes,
            long contentLength,
            DownloadProgress progress)
            throws IOException {
        MessageDigest digest = Sha256.newDigest();
        long count = 0;
        byte[] buffer = new byte[BUFFER_SIZE];
        try (OutputStream output = new DigestOutputStream(
                Files.newOutputStream(
                        destination,
                        StandardOpenOption.CREATE,
                        StandardOpenOption.TRUNCATE_EXISTING,
                        StandardOpenOption.WRITE),
                digest)) {
            while (true) {
                int read = body.read(buffer);
                if (read == -1) {
                    break;
                }
                if (read == 0) {
                    continue;
                }
                if (read > maxBytes - count) {
                    throw new IOException("download exceeds maximum size of " + maxBytes + " bytes");
                }
                output.write(buffer, 0, read);
                count += read;
                try {
                    progress.update(count, contentLength);
                } catch (Throwable ignored) {
                    // Progress reporting must not fail the download.
                }
            }
        }
        if (contentLength >= 0 && contentLength != count) {
            throw new IOException("download size did not match Content-Length");
        }
        return new Response(200, null, count, Sha256.hex(digest.digest()));
    }

    private static boolean isRedirect(int status) {
        return status == 301 || status == 302 || status == 303 || status == 307 || status == 308;
    }

    private static void closeQuietly(InputStream stream) {
        try {
            stream.close();
        } catch (IOException ignored) {
            // The timeout failure is more useful.
        }
    }

    private static void require(boolean condition, String message) throws IOException {
        if (!condition) {
            throw new IOException(message);
        }
    }

    /** Disables environment/system proxy selection for release downloads. */
    private static final class NoProxySelector extends ProxySelector {
        private static final List<Proxy> NO_PROXY = List.of(Proxy.NO_PROXY);

        @Override
        public List<Proxy> select(URI uri) {
            return NO_PROXY;
        }

        @Override
        public void connectFailed(URI uri, SocketAddress sa, IOException ioe) {
            // No proxy is used, so nothing to report.
        }
    }
}
