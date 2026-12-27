package dev.mcgost.mod.download;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import dev.mcgost.mod.testing.TestReleaseFixtures;
import java.io.IOException;
import java.net.URI;
import java.nio.file.Path;
import java.time.Duration;
import java.util.List;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ReleaseDownloaderTest {
    private static final String DIGEST = TestReleaseFixtures.sha256Hex("mc-gost test binary");
    private static final URI START = TestReleaseFixtures.startUrl();

    @TempDir
    Path tempDir;

    @Test
    void urlPolicyAllowsOnlyHttpsGitHubHosts() throws Exception {
        ReleaseDownloader.validateUrl(START);
        ReleaseDownloader.validateUrl(URI.create(
                "https://objects.githubusercontent.com/github-production-release-asset-123?X-Amz-Algorithm=AWS4"));

        String[] rejected = {
            "http://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/file",
            "https://user@github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/file",
            "https://github.com:8443/NathanAdhitya/mc-gost/releases/download/v1.2.3/file",
            "https://evil.example/file",
            "https://github.com.evil.example/file",
            "https://githubusercontent.com/file",
            "https://github.com/file#fragment",
            "/relative/file",
        };
        for (String url : rejected) {
            assertThrows(IOException.class, () -> ReleaseDownloader.validateUrl(URI.create(url)), url);
        }
    }

    @Test
    void forwardsProgressFromFinalResponse() throws Exception {
        List<String> progress = new CopyOnWriteArrayList<>();
        ReleaseDownloader.Fetcher fetcher = (url, destination, maxBytes, timeout, callback) -> {
            callback.update(5, 10);
            callback.update(10, 10);
            return new ReleaseDownloader.Response(200, null, 10, DIGEST);
        };
        ReleaseDownloader downloader = new ReleaseDownloader(fetcher);

        DownloadResult result = downloader.download(
                START,
                tempDir.resolve("out"),
                1024,
                Duration.ofSeconds(5),
                (downloaded, total) -> progress.add(downloaded + "/" + total));

        assertEquals(10, result.size());
        assertEquals(List.of("5/10", "10/10"), progress);
    }

    @Test
    void succeedsWithVerifiedDigest() throws Exception {
        ReleaseDownloader downloader = new ReleaseDownloader(
                (url, destination, maxBytes, timeout, progress) ->
                        new ReleaseDownloader.Response(200, null, 123, DIGEST));
        DownloadResult result = downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5));
        assertEquals(123, result.size());
        assertEquals(DIGEST, result.sha256());
    }

    @Test
    void followsHttpsRedirectsWithinBudget() throws Exception {
        List<URI> requested = new CopyOnWriteArrayList<>();
        ReleaseDownloader downloader = new ReleaseDownloader(
                (url, destination, maxBytes, timeout, progress) -> {
                    requested.add(url);
                    if (url.getPath().endsWith("/start")) {
                        return new ReleaseDownloader.Response(302, "/middle", 0, null);
                    }
                    if (url.getPath().endsWith("/middle")) {
                        return new ReleaseDownloader.Response(301, "https://github.com/final", 0, null);
                    }
                    return new ReleaseDownloader.Response(200, null, 10, DIGEST);
                });

        DownloadResult result = downloader.download(
                URI.create("https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/start"),
                tempDir.resolve("out"),
                1024,
                Duration.ofSeconds(5));

        assertEquals(DIGEST, result.sha256());
        assertEquals(3, requested.size());
        assertEquals("https://github.com/final", requested.get(2).toString());
    }

    @Test
    void rejectsTooManyRedirects() {
        AtomicInteger calls = new AtomicInteger();
        ReleaseDownloader downloader = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) -> {
            calls.incrementAndGet();
            return new ReleaseDownloader.Response(302, "/loop", 0, null);
        });
        IOException error = assertThrows(
                IOException.class,
                () -> downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(error.getMessage().contains("too many"));
        assertEquals(4, calls.get());
    }

    @Test
    void rejectsHttpDowngradeBeforeRequestingRedirectTarget() {
        List<URI> requested = new CopyOnWriteArrayList<>();
        ReleaseDownloader downloader = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) -> {
            requested.add(url);
            return new ReleaseDownloader.Response(302, "http://github.com/other", 0, null);
        });
        IOException error = assertThrows(
                IOException.class,
                () -> downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(error.getMessage().contains("HTTPS"));
        assertEquals(1, requested.size());
    }

    @Test
    void rejectsForeignRedirectHostAndMissingLocation() {
        ReleaseDownloader foreign = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) ->
                new ReleaseDownloader.Response(302, "https://evil.example/file", 0, null));
        IOException hostError = assertThrows(
                IOException.class,
                () -> foreign.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(hostError.getMessage().contains("host"));

        ReleaseDownloader missing = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) ->
                new ReleaseDownloader.Response(302, null, 0, null));
        IOException locationError = assertThrows(
                IOException.class,
                () -> missing.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(locationError.getMessage().contains("Location"));
    }

    @Test
    void rejectsNonSuccessStatusAndInvalidDigest() {
        ReleaseDownloader notFound = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) ->
                new ReleaseDownloader.Response(404, null, 0, null));
        IOException statusError = assertThrows(
                IOException.class,
                () -> notFound.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(statusError.getMessage().contains("404"));

        ReleaseDownloader invalidDigest = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) ->
                new ReleaseDownloader.Response(200, null, 1, "ABC"));
        assertThrows(
                IOException.class,
                () -> invalidDigest.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
    }

    @Test
    void rejectsMissingResponseAndExpiredDeadline() {
        ReleaseDownloader nullResponse = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) -> null);
        assertThrows(
                IOException.class,
                () -> nullResponse.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));

        ReleaseDownloader slow = new ReleaseDownloader((url, destination, maxBytes, timeout, progress) -> {
            long started = System.nanoTime();
            long waitNanos = timeout.toNanos();
            while (System.nanoTime() - started < waitNanos) {
                Thread.onSpinWait();
            }
            return new ReleaseDownloader.Response(302, "/next", 0, null);
        });
        IOException timeoutError = assertThrows(
                IOException.class,
                () -> slow.download(START, tempDir.resolve("out"), 1024, Duration.ofMillis(10)));
        assertTrue(timeoutError.getMessage().contains("timed out"));
    }
}
