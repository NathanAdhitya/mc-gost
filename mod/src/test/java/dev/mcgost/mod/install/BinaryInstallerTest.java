package dev.mcgost.mod.install;

import dev.mcgost.mod.download.DownloadProgress;
import dev.mcgost.mod.download.DownloadResult;
import dev.mcgost.mod.download.Downloader;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.ManifestException;
import dev.mcgost.mod.release.TargetPlatform;
import dev.mcgost.mod.testing.TestLog;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFileAttributeView;
import java.nio.file.attribute.PosixFilePermission;
import java.security.MessageDigest;
import java.time.Duration;
import java.util.EnumSet;
import java.util.HexFormat;
import java.util.List;
import java.util.Set;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class BinaryInstallerTest {
    private static final TargetPlatform LINUX = new TargetPlatform("linux", "amd64");
    private static final String ZERO_SHA = "0".repeat(64);
    private static final String BINARY_CONTENT = "#!/bin/sh\nexit 0\n";

    @TempDir
    Path tempDir;

    @Test
    void installsVerifiedBinaryWithTemporaryFileAndAtomicMove() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        FakeDownloader downloader = new FakeDownloader(data, sha);
        BinaryInstaller installer = installer(downloader);

        Path installed = installer.install(manifest, LINUX, tempDir.resolve("cache"));

        Path expected = tempDir.resolve("cache/mc-gost/v1.2.3/" + sha + "/mc-gost-headless-linux-amd64");
        assertEquals(expected, installed);
        assertTrue(Files.isRegularFile(installed));
        assertEquals(BINARY_CONTENT, Files.readString(installed, StandardCharsets.UTF_8));
        assertEquals(1, downloader.calls.get());
        assertEquals(
                "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-linux-amd64",
                downloader.urls.get(0).toString());
        assertFalse(downloader.urls.get(0).toString().contains("desktop"));
        assertEquals(BinaryInstaller.MAX_BINARY_BYTES, downloader.maxBytes);
        assertEquals(BinaryInstaller.DOWNLOAD_TIMEOUT, downloader.timeout);
        assertTrue(Files.isRegularFile(installed.getParent().resolve("mc-gost-headless-linux-amd64.lock")));

        PosixFileAttributeView posix =
                Files.getFileAttributeView(installed, PosixFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
        if (posix != null) {
            assertTrue(posix.readAttributes().permissions().contains(PosixFilePermission.OWNER_EXECUTE));
        }
        try (var stream = Files.list(installed.getParent())) {
            assertFalse(stream.anyMatch(path -> path.getFileName().toString().endsWith(".part")));
        }
    }

    @Test
    void cacheHitVerifiesAndDoesNotDownloadAgain() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");

        Path first = installer(new FakeDownloader(data, sha)).install(manifest, LINUX, cache);
        FakeDownloader mustNotRun = new FakeDownloader(data, sha, new AssertionError("cache hit downloaded again"));
        Path second = installer(mustNotRun).install(manifest, LINUX, cache);

        assertEquals(first, second);
        assertEquals(0, mustNotRun.calls.get());
        assertEquals(BINARY_CONTENT, Files.readString(second, StandardCharsets.UTF_8));
    }

    @Test
    void cacheHitRestoresOwnerExecutePermission() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path installed = installer(new FakeDownloader(data, sha)).install(manifest, LINUX, cache);
        PosixFileAttributeView view =
                Files.getFileAttributeView(installed, PosixFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
        if (view == null) {
            return;
        }
        Set<PosixFilePermission> withoutExec = EnumSet.copyOf(view.readAttributes().permissions());
        withoutExec.remove(PosixFilePermission.OWNER_EXECUTE);
        view.setPermissions(withoutExec);

        FakeDownloader mustNotRun = new FakeDownloader(data, sha, new AssertionError("cache hit downloaded again"));
        Path second = installer(mustNotRun).install(manifest, LINUX, cache);

        assertEquals(installed, second);
        assertEquals(0, mustNotRun.calls.get());
        assertTrue(view.readAttributes().permissions().contains(PosixFilePermission.OWNER_EXECUTE));
    }

    @Test
    void inspectReportsMissingWithoutDownloading() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path target = cache.resolve("mc-gost/v1.2.3/" + sha + "/mc-gost-headless-linux-amd64");
        FakeDownloader mustNotRun =
                new FakeDownloader(data, sha, new AssertionError("inspect must not download"));

        BinaryInstaller.CacheInspection result = installer(mustNotRun).inspect(manifest, LINUX, cache);

        assertEquals(target, result.target());
        assertEquals(BinaryInstaller.CacheState.MISSING, result.state());
        assertFalse(result.valid());
        assertEquals(0, mustNotRun.calls.get());
    }

    @Test
    void inspectVerifiesCachedBinaryWithoutDownloading() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path installed = installer(new FakeDownloader(data, sha)).install(manifest, LINUX, cache);
        FakeDownloader mustNotRun =
                new FakeDownloader(data, sha, new AssertionError("inspect must not download"));

        BinaryInstaller.CacheInspection result = installer(mustNotRun).inspect(manifest, LINUX, cache);

        assertEquals(installed, result.target());
        assertEquals(BinaryInstaller.CacheState.VALID, result.state());
        assertTrue(result.valid());
        assertEquals(0, mustNotRun.calls.get());
    }

    @Test
    void inspectReportsInvalidCachedFileAndLeavesItUntouched() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path installed = installer(new FakeDownloader(data, sha)).install(manifest, LINUX, cache);
        Files.writeString(installed, "tampered", StandardCharsets.UTF_8);
        FakeDownloader mustNotRun =
                new FakeDownloader(data, sha, new AssertionError("inspect must not download"));

        BinaryInstaller.CacheInspection result = installer(mustNotRun).inspect(manifest, LINUX, cache);

        assertEquals(installed, result.target());
        assertEquals(BinaryInstaller.CacheState.INVALID, result.state());
        assertFalse(result.valid());
        assertEquals("tampered", Files.readString(installed, StandardCharsets.UTF_8));
        assertEquals(0, mustNotRun.calls.get());
    }

    @Test
    void corruptCachedFileIsRepaired() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");

        Path installed = installer(new FakeDownloader(data, sha)).install(manifest, LINUX, cache);
        Files.writeString(installed, "tampered", StandardCharsets.UTF_8);

        FakeDownloader repair = new FakeDownloader(data, sha);
        Path repaired = installer(repair).install(manifest, LINUX, cache);
        assertEquals(installed, repaired);
        assertEquals(1, repair.calls.get());
        assertEquals(BINARY_CONTENT, Files.readString(repaired, StandardCharsets.UTF_8));
    }

    @Test
    void checksumMismatchNeverInstallsOrLeavesTempFile() throws Exception {
        byte[] original = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        byte[] tampered = "malicious".getBytes(StandardCharsets.UTF_8);
        String expected = sha256(original);
        BuildManifest manifest = manifest("v1.2.3", expected);
        Path cache = tempDir.resolve("cache");

        // The downloader claims the expected digest but writes different bytes.
        FakeDownloader lying = new FakeDownloader(tampered, expected);
        assertThrows(
                ChecksumMismatchException.class,
                () -> installer(lying).install(manifest, LINUX, cache));

        Path targetDir = cache.resolve("mc-gost/v1.2.3/" + expected);
        assertFalse(Files.exists(targetDir.resolve("mc-gost-headless-linux-amd64")));
        if (Files.isDirectory(targetDir)) {
            try (var stream = Files.list(targetDir)) {
                assertFalse(stream.anyMatch(path -> path.getFileName().toString().endsWith(".part")));
            }
        }
    }

    @Test
    void reportedDigestMismatchNeverInstalls() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String expected = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", expected);
        FakeDownloader wrongDigest = new FakeDownloader(data, "f".repeat(64));
        assertThrows(
                ChecksumMismatchException.class,
                () -> installer(wrongDigest).install(manifest, LINUX, tempDir.resolve("cache")));
        assertFalse(Files.exists(tempDir.resolve("cache/mc-gost/v1.2.3/" + expected + "/mc-gost-headless-linux-amd64")));
    }

    @Test
    void rejectsOversizedResultAndCleansTempFile() throws Exception {
        String expected = "a".repeat(64);
        BuildManifest manifest = manifest("v1.2.3", expected);
        FakeDownloader oversized = new FakeDownloader(
                new byte[0], expected, null, null, null, new DownloadResult(BinaryInstaller.MAX_BINARY_BYTES + 1, expected));
        IOException error = assertThrows(
                IOException.class,
                () -> installer(oversized).install(manifest, LINUX, tempDir.resolve("cache")));
        assertTrue(error.getMessage().contains("maximum size"));
        Path targetDir = tempDir.resolve("cache/mc-gost/v1.2.3/" + expected);
        assertFalse(Files.exists(targetDir.resolve("mc-gost-headless-linux-amd64")));
        try (var stream = Files.list(targetDir)) {
            assertFalse(stream.anyMatch(path -> path.getFileName().toString().endsWith(".part")));
        }
    }

    @Test
    void timeoutFailureCleansTempFileAndDoesNotInstall() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String expected = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", expected);
        FakeDownloader timedOut = new FakeDownloader(
                data, expected, new IOException("download timed out"));

        IOException error = assertThrows(
                IOException.class,
                () -> installer(timedOut).install(manifest, LINUX, tempDir.resolve("cache")));
        assertTrue(error.getMessage().contains("timed out"));
        Path targetDir = tempDir.resolve("cache/mc-gost/v1.2.3/" + expected);
        assertFalse(Files.exists(targetDir.resolve("mc-gost-headless-linux-amd64")));
        try (var stream = Files.list(targetDir)) {
            assertFalse(stream.anyMatch(path -> path.getFileName().toString().endsWith(".part")));
        }
    }

    @Test
    void cacheKeyIncludesReleaseTagAndChecksum() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest firstManifest = manifest("v1.2.3", sha);
        BuildManifest secondManifest = manifest("v1.2.4", sha);
        Path cache = tempDir.resolve("cache");

        Path first = installer(new FakeDownloader(data, sha)).install(firstManifest, LINUX, cache);
        Path second = installer(new FakeDownloader(data, sha)).install(secondManifest, LINUX, cache);

        assertFalse(first.equals(second));
        assertTrue(first.toString().replace('\\', '/').contains("/mc-gost/v1.2.3/" + sha + "/"));
        assertTrue(second.toString().replace('\\', '/').contains("/mc-gost/v1.2.4/" + sha + "/"));
        assertTrue(Files.isRegularFile(first));
        assertTrue(Files.isRegularFile(second));
    }

    @Test
    void serializesConcurrentInstallsWithFileLock() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");

        CountDownLatch entered = new CountDownLatch(1);
        CountDownLatch release = new CountDownLatch(1);
        FakeDownloader downloader = new FakeDownloader(data, sha, null, entered, release);
        BinaryInstaller installer = installer(downloader);
        ExecutorService pool = Executors.newFixedThreadPool(2);
        try {
            Future<Path> first = pool.submit(() -> installer.install(manifest, LINUX, cache));
            assertTrue(entered.await(5, TimeUnit.SECONDS));
            Future<Path> second = pool.submit(() -> installer.install(manifest, LINUX, cache));
            Thread.sleep(150);
            assertEquals(1, downloader.calls.get());
            release.countDown();
            Path a = first.get(5, TimeUnit.SECONDS);
            Path b = second.get(5, TimeUnit.SECONDS);
            assertEquals(a, b);
            assertEquals(1, downloader.calls.get());
        } finally {
            release.countDown();
            pool.shutdownNow();
        }
    }

    @Test
    void rejectsUnsupportedPlatform() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        FakeDownloader downloader = new FakeDownloader(data, sha);
        ManifestException error = assertThrows(
                ManifestException.class,
                () -> installer(downloader)
                        .install(manifest, new TargetPlatform("freebsd", "amd64"), tempDir.resolve("cache")));
        assertTrue(error.getMessage().contains("freebsd.amd64"));
        assertEquals(0, downloader.calls.get());

        assertThrows(
                ManifestException.class,
                () -> installer(new FakeDownloader(data, sha))
                        .inspect(manifest, new TargetPlatform("freebsd", "amd64"), tempDir.resolve("cache")));
    }

    @Test
    void rejectsSymlinkedCacheEntry() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path targetDir = cache.resolve("mc-gost/v1.2.3/" + sha);
        Files.createDirectories(targetDir);
        Path outside = tempDir.resolve("outside");
        Files.write(outside, data);
        Path target = targetDir.resolve("mc-gost-headless-linux-amd64");
        Files.createSymbolicLink(target, outside);

        FakeDownloader downloader = new FakeDownloader(data, sha);
        Path installed = installer(downloader).install(manifest, LINUX, cache);
        assertNotNull(installed);
        assertFalse(Files.isSymbolicLink(installed));
        assertEquals(1, downloader.calls.get());
        assertEquals(BINARY_CONTENT, Files.readString(installed, StandardCharsets.UTF_8));
    }

    private static BinaryInstaller installer(Downloader downloader) {
        return new BinaryInstaller(downloader, new TestLog());
    }

    @Test
    void logsExpectedCachePathAndDownloadUrlOnCacheMiss() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        TestLog log = new TestLog();
        Path cache = tempDir.resolve("cache");

        Path installed = new BinaryInstaller(new FakeDownloader(data, sha), log).install(manifest, LINUX, cache);

        String url =
                "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-linux-amd64";
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("not found in cache") && message.contains(installed.toString())));
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("downloading")
                        && message.contains(url)
                        && message.contains(installed.toString())));
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("installed verified headless binary at " + installed)));
    }

    @Test
    void logsDownloadProgressAtTenPercentSteps() throws Exception {
        byte[] data = new byte[100];
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        TestLog log = new TestLog();
        Path cache = tempDir.resolve("cache");
        Downloader downloader = new Downloader() {
            @Override
            public DownloadResult download(
                    URI source,
                    Path destination,
                    long maxBytes,
                    Duration timeout,
                    DownloadProgress progress)
                    throws IOException {
                Files.write(destination, data);
                for (int percent = 10; percent <= 100; percent += 10) {
                    progress.update(data.length * percent / 100L, data.length);
                }
                return new DownloadResult(data.length, sha);
            }
        };

        new BinaryInstaller(downloader, log).install(manifest, LINUX, cache);

        List<String> progressLogs =
                log.infos.stream().filter(message -> message.contains("download progress")).toList();
        assertEquals(10, progressLogs.size());
        for (int index = 0; index < progressLogs.size(); index++) {
            int percent = (index + 1) * 10;
            assertTrue(progressLogs.get(index).contains(percent + "%"), progressLogs.get(index));
        }
    }

    @Test
    void logsVerifiedCacheHitWithoutDownloading() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path installed = new BinaryInstaller(new FakeDownloader(data, sha), new TestLog())
                .install(manifest, LINUX, cache);

        TestLog log = new TestLog();
        FakeDownloader mustNotRun =
                new FakeDownloader(data, sha, new AssertionError("cache hit downloaded again"));
        Path cached = new BinaryInstaller(mustNotRun, log).install(manifest, LINUX, cache);

        assertEquals(installed, cached);
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("using cached headless binary at " + cached)
                        && message.contains("SHA-256 verified")));
        assertFalse(log.infos.stream().anyMatch(message -> message.contains("downloading")));
    }

    @Test
    void logsWarningWhenCachedBinaryFailsVerification() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path installed = new BinaryInstaller(new FakeDownloader(data, sha), new TestLog())
                .install(manifest, LINUX, cache);
        Files.writeString(installed, "tampered", StandardCharsets.UTF_8);

        TestLog log = new TestLog();
        Path repaired = new BinaryInstaller(new FakeDownloader(data, sha), log)
                .install(manifest, LINUX, cache);

        assertEquals(installed, repaired);
        assertTrue(log.warns.stream().anyMatch(message ->
                message.contains("failed SHA-256 verification")
                        && message.contains(installed.toString())
                        && message.contains(sha)));
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("downloading") && message.contains(installed.toString())));
    }

    @Test
    void downloadFailureReportsExpectedPathAndDownloadUrl() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = sha256(data);
        BuildManifest manifest = manifest("v1.2.3", sha);
        Path cache = tempDir.resolve("cache");
        Path target = cache.resolve("mc-gost/v1.2.3/" + sha + "/mc-gost-headless-linux-amd64");
        TestLog log = new TestLog();
        FakeDownloader failing = new FakeDownloader(
                data, sha, new IOException("download failed with HTTP status 404"));

        IOException error = assertThrows(
                IOException.class,
                () -> new BinaryInstaller(failing, log).install(manifest, LINUX, cache));

        assertTrue(error.getMessage().contains("404"));
        assertTrue(error.getMessage().contains("https://github.com/NathanAdhitya/mc-gost"));
        assertTrue(error.getMessage().contains(target.toString()));
        assertTrue(log.infos.stream().anyMatch(message ->
                message.contains("not found in cache") && message.contains(target.toString())));
    }

    private static BuildManifest manifest(String tag, String linuxAmd64Sha) throws IOException {
        String text = String.join(
                "\n",
                "releaseTag=" + tag,
                "baseUrl=https://github.com/NathanAdhitya/mc-gost/releases/download/" + tag,
                "sha256.linux.amd64=" + linuxAmd64Sha,
                "sha256.linux.arm64=" + ZERO_SHA,
                "sha256.windows.amd64=" + ZERO_SHA,
                "sha256.windows.arm64=" + ZERO_SHA,
                "sha256.darwin.amd64=" + ZERO_SHA,
                "sha256.darwin.arm64=" + ZERO_SHA,
                "");
        return BuildManifest.parse(text);
    }

    static String sha256(byte[] data) throws Exception {
        return HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(data));
    }

    private static final class FakeDownloader implements Downloader {
        final byte[] data;
        final String sha;
        final Throwable failure;
        final CountDownLatch entered;
        final CountDownLatch release;
        final DownloadResult fixedResult;
        final AtomicInteger calls = new AtomicInteger();
        final List<URI> urls = new CopyOnWriteArrayList<>();
        volatile long maxBytes;
        volatile Duration timeout;

        FakeDownloader(byte[] data, String sha) {
            this(data, sha, null, null, null, null);
        }

        FakeDownloader(byte[] data, String sha, Throwable failure) {
            this(data, sha, failure, null, null, null);
        }

        FakeDownloader(
                byte[] data,
                String sha,
                Throwable failure,
                CountDownLatch entered,
                CountDownLatch release) {
            this(data, sha, failure, entered, release, null);
        }

        FakeDownloader(
                byte[] data,
                String sha,
                Throwable failure,
                CountDownLatch entered,
                CountDownLatch release,
                DownloadResult fixedResult) {
            this.data = data;
            this.sha = sha;
            this.failure = failure;
            this.entered = entered;
            this.release = release;
            this.fixedResult = fixedResult;
        }

        @Override
        public DownloadResult download(
                URI source,
                Path destination,
                long maxBytes,
                Duration timeout,
                DownloadProgress progress)
                throws IOException {
            calls.incrementAndGet();
            urls.add(source);
            this.maxBytes = maxBytes;
            this.timeout = timeout;
            if (entered != null) {
                entered.countDown();
            }
            if (release != null) {
                try {
                    release.await();
                } catch (InterruptedException e) {
                    Thread.currentThread().interrupt();
                    throw new IOException("interrupted", e);
                }
            }
            if (failure instanceof IOException io) {
                throw io;
            }
            if (failure instanceof RuntimeException runtime) {
                throw runtime;
            }
            if (failure instanceof Error error) {
                throw error;
            }
            if (fixedResult != null) {
                return fixedResult;
            }
            Files.write(destination, data);
            return new DownloadResult(data.length, sha);
        }
    }
}
