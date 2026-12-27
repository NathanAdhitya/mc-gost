package dev.mcgost.mod;

import java.io.IOException;
import java.net.Proxy;
import java.net.ProxySelector;
import java.net.SocketAddress;
import java.net.URI;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.net.http.HttpTimeoutException;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CancellationException;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;

/**
 * Java HttpClient implementation of one fetch. Redirects are never followed
 * here; {@link ReleaseDownloader} validates every hop before requesting it.
 */
final class JdkHttpFetcher implements HttpFetcher {
    static final Duration CONNECT_TIMEOUT = Duration.ofSeconds(10);

    private final HttpClient client;

    JdkHttpFetcher() {
        this(newDefaultClient());
    }

    JdkHttpFetcher(HttpClient client) {
        this.client = Objects.requireNonNull(client, "client");
    }

    private static HttpClient newDefaultClient() {
        return HttpClient.newBuilder()
                .connectTimeout(CONNECT_TIMEOUT)
                .followRedirects(HttpClient.Redirect.NEVER)
                .proxy(new NoProxySelector())
                .build();
    }

    @Override
    public FetchResponse fetch(URI url, Path destination, long maxBytes, Duration timeout) throws IOException {
        return fetch(url, destination, maxBytes, timeout, DownloadProgress.NONE);
    }

    @Override
    public FetchResponse fetch(
            URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException {
        Objects.requireNonNull(progress, "progress");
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

        CompletableFuture<HttpResponse<DigestFileSubscriber.Result>> future =
                client.sendAsync(request, info -> {
                    if (info.statusCode() == 200) {
                        long contentLength = info.headers().firstValueAsLong("Content-Length").orElse(-1L);
                        return new DigestFileSubscriber(destination, maxBytes, contentLength, progress);
                    }
                    return HttpResponse.BodySubscribers.replacing(null);
                });

        HttpResponse<DigestFileSubscriber.Result> response;
        try {
            long millis = Math.max(1L, timeout.toMillis());
            response = future.get(millis, TimeUnit.MILLISECONDS);
        } catch (TimeoutException e) {
            future.cancel(true);
            throw new IOException("download timed out", e);
        } catch (InterruptedException e) {
            future.cancel(true);
            Thread.currentThread().interrupt();
            throw new IOException("download interrupted", e);
        } catch (CancellationException e) {
            throw new IOException("download cancelled", e);
        } catch (ExecutionException e) {
            Throwable cause = e.getCause();
            if (cause instanceof IOException io) {
                throw io;
            }
            if (cause instanceof HttpTimeoutException) {
                throw new IOException("download timed out", cause);
            }
            throw new IOException("download failed", cause);
        }

        int status = response.statusCode();
        if (status == 200) {
            DigestFileSubscriber.Result body = response.body();
            if (body == null) {
                throw new IOException("download response had no body");
            }
            return new FetchResponse(200, null, body.size(), body.sha256());
        }
        String location = response.headers().firstValue("Location").orElse(null);
        return new FetchResponse(status, location, 0, null);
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
