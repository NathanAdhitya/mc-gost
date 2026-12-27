package dev.mcgost.mod.download;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import dev.mcgost.mod.testing.TestReleaseFixtures;
import java.io.IOException;
import java.io.OutputStream;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.TimeUnit;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ReleaseDownloaderFetchTest {
    @TempDir
    Path tempDir;

    private HttpServer server;
    private ExecutorService serverExecutor;
    private CountDownLatch slowHandlerRelease;
    private URI base;

    @BeforeEach
    void startServer() throws Exception {
        server = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
        serverExecutor = Executors.newCachedThreadPool(runnable -> {
            Thread thread = new Thread(runnable, "test-http");
            thread.setDaemon(true);
            return thread;
        });
        server.setExecutor(serverExecutor);
        slowHandlerRelease = new CountDownLatch(1);
        server.createContext("/ok", exchange -> respond(exchange, 200, "hello world".getBytes(StandardCharsets.UTF_8), -1));
        server.createContext("/chunked", exchange -> respond(exchange, 200, "chunked body".getBytes(StandardCharsets.UTF_8), 0));
        server.createContext("/redirect", exchange -> {
            exchange.getResponseHeaders().add("Location", "/ok");
            exchange.sendResponseHeaders(302, -1);
            exchange.close();
        });
        server.createContext("/missing", exchange -> {
            exchange.sendResponseHeaders(404, -1);
            exchange.close();
        });
        server.createContext("/too-large", exchange -> respond(exchange, 200, new byte[2048], -1));
        server.createContext("/chunked-too-large", exchange -> {
            exchange.sendResponseHeaders(200, 0);
            try (OutputStream out = exchange.getResponseBody()) {
                out.write(new byte[4096]);
            } catch (IOException ignored) {
                // The client may cancel once the cap is exceeded.
            }
            exchange.close();
        });
        server.createContext("/slow", exchange -> {
            try {
                slowHandlerRelease.await(5, TimeUnit.SECONDS);
            } catch (InterruptedException e) {
                Thread.currentThread().interrupt();
            }
            try {
                respond(exchange, 200, "late".getBytes(StandardCharsets.UTF_8), -1);
            } catch (IOException ignored) {
                // Client already timed out or the server is stopping.
            }
        });
        server.start();
        base = URI.create("http://127.0.0.1:" + server.getAddress().getPort());
    }

    @AfterEach
    void stopServer() throws InterruptedException {
        if (slowHandlerRelease != null) {
            slowHandlerRelease.countDown();
        }
        if (server != null) {
            server.stop(0);
        }
        if (serverExecutor != null) {
            serverExecutor.shutdownNow();
            assertTrue(serverExecutor.awaitTermination(5, TimeUnit.SECONDS), "server executor did not shut down");
        }
    }

    private static void respond(HttpExchange exchange, int status, byte[] body, int length) throws IOException {
        exchange.sendResponseHeaders(status, length == -1 ? body.length : length);
        try (OutputStream out = exchange.getResponseBody()) {
            out.write(body);
        }
        exchange.close();
    }

    @Test
    void streamsBodyToDestinationAndHashesIt() throws Exception {
        Path destination = tempDir.resolve("body.bin");
        ReleaseDownloader fetcher = ReleaseDownloader.createDefault();
        List<long[]> progress = new CopyOnWriteArrayList<>();
        ReleaseDownloader.Response response = fetcher.fetchOnce(
                base.resolve("/ok"),
                destination,
                1024,
                Duration.ofSeconds(5),
                (downloaded, total) -> progress.add(new long[] {downloaded, total}));

        assertEquals(200, response.statusCode());
        assertEquals(11, response.size());
        assertEquals(TestReleaseFixtures.sha256Hex("hello world".getBytes(StandardCharsets.UTF_8)), response.sha256());
        assertEquals("hello world", Files.readString(destination, StandardCharsets.UTF_8));
        assertEquals(11, progress.get(progress.size() - 1)[0]);
        assertEquals(11, progress.get(progress.size() - 1)[1]);
    }

    @Test
    void streamsChunkedBodyWithoutContentLength() throws Exception {
        Path destination = tempDir.resolve("chunked.bin");
        List<long[]> progress = new CopyOnWriteArrayList<>();
        ReleaseDownloader.Response response = ReleaseDownloader.createDefault().fetchOnce(
                base.resolve("/chunked"),
                destination,
                1024,
                Duration.ofSeconds(5),
                (downloaded, total) -> progress.add(new long[] {downloaded, total}));
        assertEquals(200, response.statusCode());
        assertEquals(12, response.size());
        assertEquals("chunked body", Files.readString(destination, StandardCharsets.UTF_8));
        assertEquals(12, progress.get(progress.size() - 1)[0]);
        assertEquals(-1, progress.get(progress.size() - 1)[1]);
    }

    @Test
    void returnsRedirectMetadataWithoutFollowing() throws Exception {
        Path destination = tempDir.resolve("redirect.bin");
        ReleaseDownloader.Response response = ReleaseDownloader.createDefault().fetchOnce(
                base.resolve("/redirect"), destination, 1024, Duration.ofSeconds(5), DownloadProgress.NONE);
        assertEquals(302, response.statusCode());
        assertEquals("/ok", response.location());
        assertFalse(Files.exists(destination));
    }

    @Test
    void returnsNonSuccessStatus() throws Exception {
        ReleaseDownloader.Response response = ReleaseDownloader.createDefault().fetchOnce(
                base.resolve("/missing"), tempDir.resolve("missing.bin"), 1024, Duration.ofSeconds(5), DownloadProgress.NONE);
        assertEquals(404, response.statusCode());
    }

    @Test
    void rejectsOversizedContentLengthAndChunkedBody() {
        Path declared = tempDir.resolve("declared.bin");
        IOException declaredError = assertThrows(
                IOException.class,
                () -> ReleaseDownloader.createDefault().fetchOnce(
                        base.resolve("/too-large"), declared, 512, Duration.ofSeconds(5), DownloadProgress.NONE));
        assertTrue(declaredError.getMessage().contains("exceeds"));
        assertFalse(Files.exists(declared));

        Path chunked = tempDir.resolve("chunked-large.bin");
        IOException chunkedError = assertThrows(
                IOException.class,
                () -> ReleaseDownloader.createDefault().fetchOnce(
                        base.resolve("/chunked-too-large"), chunked, 512, Duration.ofSeconds(5), DownloadProgress.NONE));
        assertTrue(chunkedError.getMessage().contains("exceeds"));
    }

    @Test
    void timesOutSlowResponse() {
        long started = System.nanoTime();
        IOException error = assertThrows(
                IOException.class,
                () -> ReleaseDownloader.createDefault().fetchOnce(
                        base.resolve("/slow"), tempDir.resolve("slow.bin"), 1024, Duration.ofMillis(100), DownloadProgress.NONE));
        long elapsedMillis = (System.nanoTime() - started) / 1_000_000L;
        assertTrue(error.getMessage().contains("timed out"));
        assertTrue(elapsedMillis < 2000, "timeout took too long: " + elapsedMillis + "ms");
    }

    @Test
    void rejectsInvalidRequestTimeoutBeforeBuildingRequest() {
        for (Duration timeout : new Duration[] {null, Duration.ZERO, Duration.ofMillis(-1)}) {
            Path destination = tempDir.resolve("invalid-timeout.bin");
            IOException error = assertThrows(
                    IOException.class,
                    () -> ReleaseDownloader.createDefault().fetchOnce(
                            base.resolve("/ok"), destination, 10, timeout, DownloadProgress.NONE));
            assertTrue(error.getMessage().contains("timeout"), error.getMessage());
            assertFalse(error.getMessage().contains("URL"), error.getMessage());
            assertFalse(Files.exists(destination));
        }
    }

    @Test
    void rejectsNullProgressListener() {
        Path destination = tempDir.resolve("null-progress.bin");
        IOException error = assertThrows(
                IOException.class,
                () -> ReleaseDownloader.createDefault().fetchOnce(
                        base.resolve("/ok"), destination, 10, Duration.ofSeconds(5), null));
        assertTrue(error.getMessage().contains("progress"), error.getMessage());
        assertFalse(Files.exists(destination));
    }

    @Test
    void closesDestinationSynchronouslyWhenBodyStallsMidStream() throws Exception {
        CountDownLatch firstChunkSent = new CountDownLatch(1);
        CountDownLatch releaseLateChunk = new CountDownLatch(1);
        CountDownLatch handlerDone = new CountDownLatch(1);
        server.createContext("/stalled", exchange -> {
            try {
                exchange.sendResponseHeaders(200, 0);
                OutputStream out = exchange.getResponseBody();
                out.write(new byte[512]);
                out.flush();
                firstChunkSent.countDown();
                releaseLateChunk.await(5, TimeUnit.SECONDS);
                try {
                    out.write(new byte[512]);
                    out.flush();
                } catch (IOException ignored) {
                    // Client cancellation may close the connection.
                }
                try {
                    out.close();
                } catch (IOException ignored) {
                    // Connection may already be closed by cancellation.
                }
            } catch (Throwable ignored) {
                firstChunkSent.countDown();
            } finally {
                exchange.close();
                handlerDone.countDown();
            }
        });

        Path destination = tempDir.resolve("stalled.bin");
        ReleaseDownloader fetcher = ReleaseDownloader.createDefault();
        IOException[] failure = new IOException[1];
        Throwable[] unexpected = new Throwable[1];
        long[] elapsedNanos = new long[1];
        CountDownLatch fetchDone = new CountDownLatch(1);
        Thread fetchThread = new Thread(() -> {
            long start = System.nanoTime();
            try {
                fetcher.fetchOnce(
                        base.resolve("/stalled"),
                        destination,
                        4096,
                        Duration.ofMillis(500),
                        DownloadProgress.NONE);
                unexpected[0] = new AssertionError("fetch should time out");
            } catch (IOException e) {
                failure[0] = e;
            } catch (Throwable t) {
                unexpected[0] = t;
            } finally {
                elapsedNanos[0] = System.nanoTime() - start;
                fetchDone.countDown();
            }
        }, "test-stalled-fetch");
        fetchThread.setDaemon(true);
        fetchThread.start();

        IOException error = null;
        long sizeAfterReturn = -1L;
        try {
            assertTrue(firstChunkSent.await(2, TimeUnit.SECONDS), "server should send the first chunk");
            assertTrue(fetchDone.await(3, TimeUnit.SECONDS), "fetch should return after a bounded timeout");
            fetchThread.join(1000);
            assertFalse(fetchThread.isAlive(), "fetch thread should stop");
            assertTrue(unexpected[0] == null, String.valueOf(unexpected[0]));
            assertTrue(failure[0] != null, "fetch should fail with an IOException");
            error = failure[0];
            assertTrue(Files.exists(destination), "fetch must not delete the caller-owned destination");
            sizeAfterReturn = Files.size(destination);
            long elapsedMillis = elapsedNanos[0] / 1_000_000L;
            assertTrue(elapsedMillis < 2000, "mid-body timeout took too long: " + elapsedMillis + "ms");
        } finally {
            releaseLateChunk.countDown();
        }
        assertTrue(error.getMessage().contains("timed out"), error.getMessage());
        assertTrue(handlerDone.await(2, TimeUnit.SECONDS), "server handler should finish");
        assertEquals(sizeAfterReturn, Files.size(destination), "no writes may happen after fetch returns");
        Files.delete(destination);
        assertFalse(Files.exists(destination));
    }
}
