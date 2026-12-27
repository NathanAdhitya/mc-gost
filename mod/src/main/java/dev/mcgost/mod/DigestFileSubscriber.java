package dev.mcgost.mod;

import java.io.IOException;
import java.io.OutputStream;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Flow;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.net.http.HttpResponse;

/**
 * Streaming response body subscriber that writes to a temp file and computes
 * SHA-256 in one pass while enforcing a hard byte limit.
 */
final class DigestFileSubscriber implements HttpResponse.BodySubscriber<DigestFileSubscriber.Result> {
    record Result(long size, String sha256) {}

    private static final int BUFFER_SIZE = 8 * 1024;

    private final Path destination;
    private final long maxBytes;
    private final long contentLength;
    private final DownloadProgress progress;
    private final MessageDigest digest;
    private final CompletableFuture<Result> body = new CompletableFuture<>();
    private final byte[] buffer = new byte[BUFFER_SIZE];

    private Flow.Subscription subscription;
    private OutputStream output;
    private long count;
    private boolean finished;

    DigestFileSubscriber(
            Path destination, long maxBytes, long contentLength, DownloadProgress progress) {
        this.destination = destination;
        this.maxBytes = maxBytes;
        this.contentLength = contentLength;
        this.progress = Objects.requireNonNull(progress, "progress");
        try {
            this.digest = MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException("SHA-256 is unavailable", e);
        }
    }

    @Override
    public CompletionStage<Result> getBody() {
        return body;
    }

    @Override
    public void onSubscribe(Flow.Subscription subscription) {
        this.subscription = subscription;
        if (contentLength > maxBytes) {
            subscription.cancel();
            finished = true;
            body.completeExceptionally(new IOException(
                    "download exceeds maximum size of " + maxBytes + " bytes"));
            return;
        }
        try {
            output = Files.newOutputStream(
                    destination,
                    StandardOpenOption.CREATE,
                    StandardOpenOption.TRUNCATE_EXISTING,
                    StandardOpenOption.WRITE);
        } catch (Throwable t) {
            subscription.cancel();
            finished = true;
            body.completeExceptionally(t);
            return;
        }
        subscription.request(1);
    }

    @Override
    public void onNext(List<ByteBuffer> items) {
        if (finished || body.isDone()) {
            return;
        }
        try {
            if (output == null) {
                throw new IOException("download output is not open");
            }
            for (ByteBuffer item : items) {
                while (item.hasRemaining()) {
                    if (count >= maxBytes) {
                        throw new IOException("download exceeds maximum size of " + maxBytes + " bytes");
                    }
                    long allowed = maxBytes - count;
                    int n = (int) Math.min(Math.min(item.remaining(), buffer.length), allowed);
                    if (n <= 0) {
                        throw new IOException("download exceeds maximum size of " + maxBytes + " bytes");
                    }
                    item.get(buffer, 0, n);
                    output.write(buffer, 0, n);
                    digest.update(buffer, 0, n);
                    count += n;
                }
            }
            try {
                progress.update(count, contentLength);
            } catch (Throwable ignored) {
                // Progress reporting must not fail the download.
            }
            subscription.request(1);
        } catch (Throwable t) {
            fail(t);
        }
    }

    @Override
    public void onError(Throwable throwable) {
        if (finished) {
            return;
        }
        finished = true;
        closeQuietly();
        body.completeExceptionally(throwable);
    }

    @Override
    public void onComplete() {
        if (finished) {
            return;
        }
        finished = true;
        try {
            closeQuietly();
            if (contentLength >= 0 && contentLength != count) {
                throw new IOException("download size did not match Content-Length");
            }
            body.complete(new Result(count, HexFormat.of().formatHex(digest.digest())));
        } catch (Throwable t) {
            body.completeExceptionally(t);
        }
    }

    private void fail(Throwable cause) {
        if (finished) {
            return;
        }
        finished = true;
        if (subscription != null) {
            try {
                subscription.cancel();
            } catch (Throwable ignored) {
                // Nothing else to do.
            }
        }
        closeQuietly();
        body.completeExceptionally(cause);
    }

    private void closeQuietly() {
        if (output != null) {
            try {
                output.close();
            } catch (Throwable ignored) {
                // The original failure is more useful.
            }
            output = null;
        }
    }
}
