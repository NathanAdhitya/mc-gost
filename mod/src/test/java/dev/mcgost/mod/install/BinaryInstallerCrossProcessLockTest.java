package dev.mcgost.mod.install;

import dev.mcgost.mod.download.DownloadProgress;
import dev.mcgost.mod.download.DownloadResult;
import dev.mcgost.mod.download.Downloader;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.TargetPlatform;
import dev.mcgost.mod.testing.TestLog;
import dev.mcgost.mod.testing.TestReleaseFixtures;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.BufferedReader;
import java.io.File;
import java.io.IOException;
import java.io.InputStreamReader;
import java.io.OutputStream;
import java.net.URI;
import java.net.URISyntaxException;
import java.net.URL;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.attribute.PosixFileAttributeView;
import java.nio.file.attribute.PosixFilePermission;
import java.security.CodeSource;
import java.time.Duration;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Set;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.CountDownLatch;
import java.util.concurrent.ExecutorService;
import java.util.concurrent.Executors;
import java.util.concurrent.Future;
import java.util.concurrent.TimeUnit;
import java.util.concurrent.TimeoutException;
import java.util.concurrent.atomic.AtomicInteger;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class BinaryInstallerCrossProcessLockTest {
    private static final String BINARY_CONTENT = "#!/bin/sh\nexit 0\n";

    @TempDir
    Path tempDir;

    @Test
    void blocksInstallWhileAnotherProcessHoldsCacheLock() throws Exception {
        byte[] data = BINARY_CONTENT.getBytes(StandardCharsets.UTF_8);
        String sha = TestReleaseFixtures.sha256Hex(data);
        TargetPlatform platform = TestReleaseFixtures.LINUX_AMD64;
        BuildManifest manifest = TestReleaseFixtures.manifestWithChecksum(platform, sha);
        Path cache = tempDir.resolve("cache");
        Path expected = TestReleaseFixtures.cacheBinaryPath(cache, manifest, platform);
        Path lockPath = expected.resolveSibling(expected.getFileName() + ".lock");
        Files.createDirectories(lockPath.getParent());

        Process process = startLockHolder(lockPath);
        List<String> output = new CopyOnWriteArrayList<>();
        CountDownLatch locked = new CountDownLatch(1);
        Thread outputReader = new Thread(() -> {
            try (BufferedReader stdout = new BufferedReader(
                    new InputStreamReader(process.getInputStream(), StandardCharsets.UTF_8))) {
                String line;
                while ((line = stdout.readLine()) != null) {
                    output.add(line);
                    if (CacheLockHolderHelper.LOCKED_MARKER.equals(line)) {
                        locked.countDown();
                    }
                }
            } catch (IOException ignored) {
                // Process exit closes the stream; assertions use the captured output.
            } finally {
                locked.countDown();
            }
        }, "test-cache-lock-holder-output");
        outputReader.setDaemon(true);
        outputReader.start();

        FakeDownloader downloader = new FakeDownloader(data, sha);
        BinaryInstaller installer = new BinaryInstaller(downloader, new TestLog());
        ExecutorService pool = Executors.newSingleThreadExecutor();
        try {
            assertTrue(
                    locked.await(10, TimeUnit.SECONDS),
                    "lock holder did not report readiness; output=" + output);
            assertTrue(
                    output.contains(CacheLockHolderHelper.LOCKED_MARKER),
                    "lock holder exited before acquiring lock; output=" + output);

            Future<Path> installation = pool.submit(() -> installer.install(manifest, platform, cache));
            assertThrows(TimeoutException.class, () -> installation.get(500, TimeUnit.MILLISECONDS));
            assertEquals(0, downloader.calls.get(), "install must not download while the lock is held");
            assertFalse(Files.exists(expected), "install must not create the binary while the lock is held");

            try (OutputStream stdin = process.getOutputStream()) {
                stdin.write((CacheLockHolderHelper.RELEASE_COMMAND + "\n")
                        .getBytes(StandardCharsets.UTF_8));
                stdin.flush();
            }
            assertTrue(process.waitFor(10, TimeUnit.SECONDS), "lock holder did not exit after release");
            assertEquals(0, process.exitValue(), "lock holder failed; output=" + output);
            outputReader.join(TimeUnit.SECONDS.toMillis(5));
            assertTrue(
                    output.contains(CacheLockHolderHelper.RELEASED_MARKER),
                    "lock holder did not report release; output=" + output);

            Path installed = installation.get(10, TimeUnit.SECONDS);
            assertEquals(expected, installed);
            assertEquals(1, downloader.calls.get());
            assertTrue(Files.isRegularFile(installed, LinkOption.NOFOLLOW_LINKS));
            assertEquals(BINARY_CONTENT, Files.readString(installed, StandardCharsets.UTF_8));
            assertEquals(sha, TestReleaseFixtures.sha256Hex(Files.readAllBytes(installed)));
            PosixFileAttributeView posix =
                    Files.getFileAttributeView(installed, PosixFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
            if (posix != null) {
                assertTrue(posix.readAttributes().permissions().contains(PosixFilePermission.OWNER_EXECUTE));
            }
            try (var stream = Files.list(installed.getParent())) {
                assertFalse(stream.anyMatch(path -> path.getFileName().toString().endsWith(".part")));
            }
        } finally {
            if (process.isAlive()) {
                process.destroy();
                if (!process.waitFor(5, TimeUnit.SECONDS)) {
                    process.destroyForcibly();
                    process.waitFor(5, TimeUnit.SECONDS);
                }
            }
            pool.shutdownNow();
            pool.awaitTermination(5, TimeUnit.SECONDS);
            outputReader.join(TimeUnit.SECONDS.toMillis(5));
        }
    }

    private static Process startLockHolder(Path lockPath) throws IOException {
        String javaExecutable = Path.of(
                        System.getProperty("java.home"),
                        "bin",
                        isWindows() ? "java.exe" : "java")
                .toString();
        ProcessBuilder builder = new ProcessBuilder(
                javaExecutable,
                "-cp",
                testRuntimeClasspath(),
                CacheLockHolderHelper.class.getName(),
                lockPath.toString());
        builder.redirectErrorStream(true);
        return builder.start();
    }

    private static String testRuntimeClasspath() {
        Set<String> entries = new LinkedHashSet<>();
        String current = System.getProperty("java.class.path", "");
        if (!current.isBlank()) {
            for (String entry : current.split(Pattern.quote(File.pathSeparator))) {
                if (!entry.isBlank()) {
                    entries.add(entry);
                }
            }
        }
        addCodeSource(entries, CacheLockHolderHelper.class);
        addCodeSource(entries, BinaryInstaller.class);
        return String.join(File.pathSeparator, entries);
    }

    private static void addCodeSource(Set<String> entries, Class<?> type) {
        try {
            CodeSource source = type.getProtectionDomain().getCodeSource();
            if (source == null) {
                return;
            }
            URL location = source.getLocation();
            if (location != null) {
                entries.add(Path.of(location.toURI()).toAbsolutePath().toString());
            }
        } catch (URISyntaxException | RuntimeException ignored) {
            // Fall back to the entries already collected from java.class.path.
        }
    }

    private static boolean isWindows() {
        return System.getProperty("os.name", "").toLowerCase(java.util.Locale.ROOT).contains("windows");
    }

    private static final class FakeDownloader implements Downloader {
        final byte[] data;
        final String sha;
        final AtomicInteger calls = new AtomicInteger();

        FakeDownloader(byte[] data, String sha) {
            this.data = data;
            this.sha = sha;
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
            Files.write(destination, data);
            return new DownloadResult(data.length, sha);
        }
    }
}
