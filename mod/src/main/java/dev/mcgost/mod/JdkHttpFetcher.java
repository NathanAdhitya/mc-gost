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
    public FetchResponse fetch(
            URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress progress)
            throws IOException {
        if (progress == null) {
            throw new IOException("download progress listener is required");
        }
        if (timeout == null || timeout.isZero() || timeout.isNegative()) {
            throw new IOException("download timeout must be positive");
        }
        if (url == null) {
            throw new IOException("download URL is required");
        }
        if (destination == null) {
            throw new IOException("download destination is required");
        }
        if (maxBytes <= 0) {
            throw new IOException("download size limit must be positive");
        }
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

        SubscriberHolder subscriber = new SubscriberHolder();
        CompletableFuture<HttpResponse<DigestFileSubscriber.Result>> future =
                client.sendAsync(request, info -> {
                    if (info.statusCode() == 200) {
                        long contentLength = info.headers().firstValueAsLong("Content-Length").orElse(-1L);
                        return subscriber.create(destination, maxBytes, contentLength, progress);
                    }
                    return HttpResponse.BodySubscribers.replacing(null);
                });

        HttpResponse<DigestFileSubscriber.Result> response;
        try {
            long millis = Math.max(1L, timeout.toMillis());
            response = future.get(millis, TimeUnit.MILLISECONDS);
        } catch (TimeoutException e) {
            future.cancel(true);
            IOException failure = new IOException("download timed out", e);
            subscriber.abort(failure);
            throw failure;
        } catch (InterruptedException e) {
            future.cancel(true);
            IOException failure = new IOException("download interrupted", e);
            subscriber.abort(failure);
            Thread.currentThread().interrupt();
            throw failure;
        } catch (CancellationException e) {
            IOException failure = new IOException("download cancelled", e);
            subscriber.abort(failure);
            throw failure;
        } catch (ExecutionException e) {
            Throwable cause = e.getCause();
            IOException failure;
            if (cause instanceof HttpTimeoutException) {
                failure = new IOException("download timed out", cause);
            } else if (cause instanceof IOException io) {
                failure = io;
            } else {
                failure = new IOException("download failed", cause);
            }
            subscriber.abort(failure);
            throw failure;
        }

        int status = response.statusCode();
        if (status == 200) {
            DigestFileSubscriber.Result body = response.body();
            if (body == null) {
                IOException failure = new IOException("download response had no body");
                subscriber.abort(failure);
                throw failure;
            }
            return new FetchResponse(200, null, body.size(), body.sha256());
        }
        String location = response.headers().firstValue("Location").orElse(null);
        return new FetchResponse(status, location, 0, null);
    }

    /**
     * Holds the body subscriber created by the response handler so fetch
     * failures can synchronously close its stream before returning.
     */
    private static final class SubscriberHolder {
        private DigestFileSubscriber subscriber;
        private boolean aborted;
        private Throwable abortCause;

        synchronized DigestFileSubscriber create(
                Path destination, long maxBytes, long contentLength, DownloadProgress progress) {
            DigestFileSubscriber created =
                    new DigestFileSubscriber(destination, maxBytes, contentLength, progress);
            subscriber = created;
            if (aborted) {
                created.abort(abortCause != null ? abortCause : new IOException("download aborted"));
            }
            return created;
        }

        void abort(Throwable cause) {
            DigestFileSubscriber target;
            synchronized (this) {
                if (!aborted) {
                    aborted = true;
                    abortCause = cause;
                }
                target = subscriber;
            }
            if (target != null) {
                target.abort(cause);
            }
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
