package dev.mcgost.mod.launch;

import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.TimeUnit;

/** Configurable in-memory Process for supervisor tests. */
final class FakeProcess extends Process {
    final List<String> events = new CopyOnWriteArrayList<>();
    final CountDownLatch exited = new CountDownLatch(1);
    final RecordingStdin stdin = new RecordingStdin();
    volatile boolean waitInterrupted;
    volatile Thread waitThread;

    private final byte[] output;
    private final int exitCode;
    private final boolean exitOnStdinClose;
    private final boolean exitOnDestroy;

    FakeProcess(byte[] output, int exitCode, boolean exitOnStdinClose, boolean exitOnDestroy) {
        this.output = output;
        this.exitCode = exitCode;
        this.exitOnStdinClose = exitOnStdinClose;
        this.exitOnDestroy = exitOnDestroy;
    }

    static FakeProcess withOutput(String text, boolean exitOnStdinClose) {
        return new FakeProcess(text.getBytes(StandardCharsets.UTF_8), 0, exitOnStdinClose, true);
    }

    void finish() {
        exited.countDown();
    }

    @Override
    public OutputStream getOutputStream() {
        return stdin;
    }

    @Override
    public InputStream getInputStream() {
        return new ByteArrayInputStream(output);
    }

    @Override
    public InputStream getErrorStream() {
        return new ByteArrayInputStream(new byte[0]);
    }

    @Override
    public int waitFor() throws InterruptedException {
        waitThread = Thread.currentThread();
        try {
            exited.await();
        } catch (InterruptedException e) {
            waitInterrupted = true;
            throw e;
        }
        return exitCode;
    }

    @Override
    public boolean waitFor(long timeout, TimeUnit unit) throws InterruptedException {
        try {
            return exited.await(timeout, unit);
        } catch (InterruptedException e) {
            waitInterrupted = true;
            throw e;
        }
    }

    @Override
    public int exitValue() {
        if (exited.getCount() > 0) {
            throw new IllegalThreadStateException("process is still running");
        }
        return exitCode;
    }

    @Override
    public void destroy() {
        events.add("destroy");
        if (exitOnDestroy) {
            finish();
        }
    }

    @Override
    public Process destroyForcibly() {
        events.add("destroy-forcibly");
        finish();
        return this;
    }

    @Override
    public boolean isAlive() {
        return exited.getCount() > 0;
    }

    final class RecordingStdin extends OutputStream {
        private volatile boolean closed;

        @Override
        public void write(int b) {
            // The child never receives stdin data from the mod.
        }

        @Override
        public void close() throws IOException {
            if (closed) {
                return;
            }
            closed = true;
            events.add("stdin-close");
            if (exitOnStdinClose) {
                finish();
            }
        }

        boolean closed() {
            return closed;
        }
    }
}
