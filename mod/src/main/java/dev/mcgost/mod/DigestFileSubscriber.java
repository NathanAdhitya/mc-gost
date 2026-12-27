package dev.mcgost.mod;

import java.io.IOException;
import java.io.OutputStream;
import java.net.http.HttpResponse;
import java.nio.ByteBuffer;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.List;
import java.util.Objects;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.CompletionStage;
import java.util.concurrent.Flow;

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
    private final Object lock = new Object();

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

    /**
     * Synchronously stops all further writes, closes any open destination
     * stream, cancels the upstream subscription, and completes the body
     * exceptionally. Safe to call multiple times from any thread.
     */
    void abort(Throwable cause) {
        Throwable failure = cause != null ? cause : new IOException("download aborted");
        Flow.Subscription toCancel;
        boolean complete;
        synchronized (lock) {
            toCancel = subscription;
            if (!finished) {
                finished = true;
                closeOutputLocked();
            }
            complete = !body.isDone();
        }
        cancelQuietly(toCancel);
        if (complete) {
            body.completeExceptionally(failure);
        }
    }

    @Override
    public void onSubscribe(Flow.Subscription subscription) {
        if (subscription == null) {
            fail(new IOException("download subscription is missing"));
            return;
        }
        boolean cancelNew = false;
        boolean request = false;
        Throwable failure = null;
        synchronized (lock) {
            if (this.subscription != null) {
                cancelNew = true;
            } else {
                this.subscription = subscription;
                if (finished) {
                    cancelNew = true;
                } else if (contentLength > maxBytes) {
                    finished = true;
                    failure = new IOException("download exceeds maximum size of " + maxBytes + " bytes");
                    cancelNew = true;
                } else {
                    try {
                        output = Files.newOutputStream(
                                destination,
                                StandardOpenOption.CREATE,
                                StandardOpenOption.TRUNCATE_EXISTING,
                                StandardOpenOption.WRITE);
                        request = true;
                    } catch (Throwable t) {
                        finished = true;
                        failure = t;
                        cancelNew = true;
                    }
                }
            }
        }
        if (failure != null) {
            cancelQuietly(subscription);
            body.completeExceptionally(failure);
        } else if (cancelNew) {
            cancelQuietly(subscription);
        } else if (request) {
            subscription.request(1);
        }
    }

    @Override
    public void onNext(List<ByteBuffer> items) {
        if (items == null) {
            fail(new IOException("download body items are missing"));
            return;
        }
        Throwable failure = null;
        long progressCount = -1L;
        synchronized (lock) {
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
                progressCount = count;
            } catch (Throwable t) {
                failure = t;
            }
        }
        if (failure != null) {
            fail(failure);
            return;
        }
        if (progressCount >= 0L) {
            try {
                progress.update(progressCount, contentLength);
            } catch (Throwable ignored) {
                // Progress reporting must not fail the download.
            }
            Flow.Subscription next = null;
            synchronized (lock) {
                if (!finished && !body.isDone()) {
                    next = subscription;
                }
            }
            if (next != null) {
                next.request(1);
            }
        }
    }

    @Override
    public void onError(Throwable throwable) {
        boolean complete = false;
        synchronized (lock) {
            if (finished) {
                return;
            }
            finished = true;
            closeOutputLocked();
            complete = !body.isDone();
        }
        if (complete) {
            body.completeExceptionally(throwable);
        }
    }

    @Override
    public void onComplete() {
        Result result = null;
        Throwable failure = null;
        synchronized (lock) {
            if (finished) {
                return;
            }
            finished = true;
            closeOutputLocked();
            if (contentLength >= 0 && contentLength != count) {
                failure = new IOException("download size did not match Content-Length");
            } else {
                result = new Result(count, Sha256.hex(digest.digest()));
            }
        }
        if (failure != null) {
            body.completeExceptionally(failure);
        } else {
            body.complete(result);
        }
    }

    private void fail(Throwable cause) {
        Flow.Subscription toCancel;
        boolean complete = false;
        synchronized (lock) {
            if (finished) {
                return;
            }
            finished = true;
            toCancel = subscription;
            closeOutputLocked();
            complete = !body.isDone();
        }
        cancelQuietly(toCancel);
        if (complete) {
            body.completeExceptionally(cause);
        }
    }

    private void closeOutputLocked() {
        if (output != null) {
            try {
                output.close();
            } catch (Throwable ignored) {
                // The original failure is more useful.
            }
            output = null;
        }
    }

    private static void cancelQuietly(Flow.Subscription subscription) {
        if (subscription == null) {
            return;
        }
        try {
            subscription.cancel();
        } catch (Throwable ignored) {
            // Cancellation is best effort.
        }
    }
}
