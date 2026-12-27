package dev.mcgost.mod;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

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
    private static final String DIGEST = "a".repeat(64);
    private static final URI START =
            URI.create("https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-linux-amd64");

    @TempDir
    Path tempDir;

    @Test
    void urlPolicyAllowsOnlyHttpsGitHubHosts() throws Exception {
        DownloadUrlPolicy policy = DownloadUrlPolicy.githubOnly();
        policy.validate(URI.create(
                "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-linux-amd64"));
        policy.validate(URI.create(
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
            assertThrows(IOException.class, () -> policy.validate(URI.create(url)), url);
        }
    }

    @Test
    void forwardsProgressFromFinalResponse() throws Exception {
        List<String> progress = new CopyOnWriteArrayList<>();
        HttpFetcher fetcher = new HttpFetcher() {
            @Override
            public FetchResponse fetch(URI url, Path destination, long maxBytes, Duration timeout) {
                throw new AssertionError("expected progress-aware fetch");
            }

            @Override
            public FetchResponse fetch(
                    URI url, Path destination, long maxBytes, Duration timeout, DownloadProgress callback) {
                callback.update(5, 10);
                callback.update(10, 10);
                return new FetchResponse(200, null, 10, DIGEST);
            }
        };
        ReleaseDownloader downloader = new ReleaseDownloader(fetcher, DownloadUrlPolicy.githubOnly());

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
                (url, destination, maxBytes, timeout) -> new FetchResponse(200, null, 123, DIGEST),
                DownloadUrlPolicy.githubOnly());
        DownloadResult result = downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5));
        assertEquals(123, result.size());
        assertEquals(DIGEST, result.sha256());
    }

    @Test
    void followsHttpsRedirectsWithinBudget() throws Exception {
        List<URI> requested = new CopyOnWriteArrayList<>();
        ReleaseDownloader downloader = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> {
                    requested.add(url);
                    if (url.getPath().endsWith("/start")) {
                        return new FetchResponse(302, "/middle", 0, null);
                    }
                    if (url.getPath().endsWith("/middle")) {
                        return new FetchResponse(301, "https://github.com/final", 0, null);
                    }
                    return new FetchResponse(200, null, 10, DIGEST);
                },
                DownloadUrlPolicy.githubOnly());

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
        ReleaseDownloader downloader = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> {
                    calls.incrementAndGet();
                    return new FetchResponse(302, "/loop", 0, null);
                },
                DownloadUrlPolicy.githubOnly());
        IOException error = assertThrows(
                IOException.class,
                () -> downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(error.getMessage().contains("too many"));
        assertEquals(4, calls.get());
    }

    @Test
    void rejectsHttpDowngradeBeforeRequestingRedirectTarget() {
        List<URI> requested = new CopyOnWriteArrayList<>();
        ReleaseDownloader downloader = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> {
                    requested.add(url);
                    return new FetchResponse(302, "http://github.com/other", 0, null);
                },
                DownloadUrlPolicy.githubOnly());
        IOException error = assertThrows(
                IOException.class,
                () -> downloader.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(error.getMessage().contains("HTTPS"));
        assertEquals(1, requested.size());
    }

    @Test
    void rejectsForeignRedirectHostAndMissingLocation() {
        ReleaseDownloader foreign = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) ->
                        new FetchResponse(302, "https://evil.example/file", 0, null),
                DownloadUrlPolicy.githubOnly());
        IOException hostError = assertThrows(
                IOException.class,
                () -> foreign.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(hostError.getMessage().contains("host"));

        ReleaseDownloader missing = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> new FetchResponse(302, null, 0, null),
                DownloadUrlPolicy.githubOnly());
        IOException locationError = assertThrows(
                IOException.class,
                () -> missing.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(locationError.getMessage().contains("Location"));
    }

    @Test
    void rejectsNonSuccessStatusAndInvalidDigest() {
        ReleaseDownloader notFound = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> new FetchResponse(404, null, 0, null),
                DownloadUrlPolicy.githubOnly());
        IOException statusError = assertThrows(
                IOException.class,
                () -> notFound.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
        assertTrue(statusError.getMessage().contains("404"));

        ReleaseDownloader invalidDigest = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> new FetchResponse(200, null, 1, "ABC"),
                DownloadUrlPolicy.githubOnly());
        assertThrows(
                IOException.class,
                () -> invalidDigest.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));
    }

    @Test
    void rejectsMissingResponseAndExpiredDeadline() {
        ReleaseDownloader nullResponse = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> null,
                DownloadUrlPolicy.githubOnly());
        assertThrows(
                IOException.class,
                () -> nullResponse.download(START, tempDir.resolve("out"), 1024, Duration.ofSeconds(5)));

        ReleaseDownloader slow = new ReleaseDownloader(
                (url, destination, maxBytes, timeout) -> {
                    try {
                        Thread.sleep(80);
                    } catch (InterruptedException e) {
                        Thread.currentThread().interrupt();
                    }
                    return new FetchResponse(302, "/next", 0, null);
                },
                DownloadUrlPolicy.githubOnly());
        IOException timeoutError = assertThrows(
                IOException.class,
                () -> slow.download(START, tempDir.resolve("out"), 1024, Duration.ofMillis(20)));
        assertTrue(timeoutError.getMessage().contains("timed out"));
    }
}
