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
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.ScheduledFuture;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicBoolean;

/**
 * Java HttpClient implementation of one fetch. Redirects are never followed
 * here; {@link ReleaseDownloader} validates every hop before requesting it.
 */
final class JdkHttpFetcher implements HttpFetcher {
    static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(10);
    private static final int BUFFER_SIZE = 8 * 1024;
    private static final ScheduledExecutorService TIMER = Executors.newSingleThreadScheduledExecutor(runnable -> {
        Thread thread = new Thread(runnable, "mc-gost-download-timer");
        thread.setDaemon(true);
        return thread;
    });

    private final HttpClient client;

    JdkHttpFetcher() {
        this.client = HttpClient.newBuilder()
                .connectTimeout(CONNECT_TIMEOUT)
                .followRedirects(HttpClient.Redirect.NEVER)
                .proxy(new NoProxySelector())
                .build();
    }

    @Override
    public FetchResponse fetch(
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
                return new FetchResponse(status, location, 0, null);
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

    private static FetchResponse streamBody(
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
        return new FetchResponse(200, null, count, Sha256.hex(digest.digest()));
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
