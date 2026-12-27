package dev.mcgost.mod;

import java.io.IOException;
import java.io.InputStream;
import java.net.URI;
import java.nio.channels.FileChannel;
import java.nio.channels.FileLock;
import java.nio.file.AtomicMoveNotSupportedException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.StandardCopyOption;
import java.nio.file.StandardOpenOption;
import java.nio.file.attribute.PosixFileAttributeView;
import java.nio.file.attribute.PosixFilePermission;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.time.Duration;
import java.util.EnumSet;
import java.util.Objects;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ConcurrentMap;
import java.util.concurrent.locks.ReentrantLock;

/**
 * Downloads, verifies, and atomically installs the headless binary in a cache
 * keyed by release tag and SHA-256. A JVM lock plus FileChannel lock serializes
 * concurrent launches; a cached executable is re-verified on every launch.
 */
public final class BinaryInstaller {
    public static final long MAX_BINARY_BYTES = 64L * 1024L * 1024L;
    public static final Duration DOWNLOAD_TIMEOUT = Duration.ofMinutes(2);

    private static final ConcurrentMap<Path, ReentrantLock> JVM_LOCKS = new ConcurrentHashMap<>();

    /** Result of verifying the cache without downloading anything. */
    public enum CacheState {
        VALID,
        MISSING,
        INVALID
    }

    public record CacheInspection(Path target, CacheState state) {
        public CacheInspection {
            Objects.requireNonNull(target, "target");
            Objects.requireNonNull(state, "state");
        }

        public boolean valid() {
            return state == CacheState.VALID;
        }
    }

    private record CacheEntry(
            Path directory, Path target, Path lockPath, String expected, String assetName, URI url) {}

    private final BinaryDownloader downloader;
    private final ModLog log;

    public BinaryInstaller(BinaryDownloader downloader, ModLog log) {
        this.downloader = Objects.requireNonNull(downloader, "downloader");
        this.log = Objects.requireNonNull(log, "log");
    }

    private static CacheEntry cacheEntry(BuildManifest manifest, TargetPlatform platform, Path cacheRoot)
            throws IOException {
        Objects.requireNonNull(manifest, "manifest");
        Objects.requireNonNull(platform, "platform");
        Objects.requireNonNull(cacheRoot, "cacheRoot");
        String expected = manifest.checksum(platform);
        if (expected == null) {
            throw new ManifestException("manifest has no checksum for platform " + platform.key());
        }
        String assetName = platform.assetName();
        Path directory = cacheRoot.resolve("mc-gost").resolve(manifest.releaseTag()).resolve(expected);
        Path target = directory.resolve(assetName);
        Path lockPath = directory.resolve(assetName + ".lock");
        URI url = manifest.downloadUrl(platform);
        return new CacheEntry(directory, target, lockPath, expected, assetName, url);
    }

    private static ReentrantLock jvmLock(Path lockPath) {
        return JVM_LOCKS.computeIfAbsent(lockPath.toAbsolutePath().normalize(), ignored -> new ReentrantLock());
    }

    /**
     * Verifies the cache entry without downloading. A valid cached binary gets
     * owner-execute permission restored; missing or invalid files are left
     * untouched for the caller to report.
     */
    public CacheInspection inspect(BuildManifest manifest, TargetPlatform platform, Path cacheRoot) throws IOException {
        CacheEntry entry = cacheEntry(manifest, platform, cacheRoot);
        Files.createDirectories(entry.directory());
        ReentrantLock jvmLock = jvmLock(entry.lockPath());
        jvmLock.lock();
        try {
            try (FileChannel channel = FileChannel.open(
                            entry.lockPath(), StandardOpenOption.CREATE, StandardOpenOption.WRITE);
                    FileLock fileLock = channel.lock()) {
                if (!fileLock.isValid()) {
                    throw new IOException("could not lock binary cache entry");
                }
                if (isValidCachedFile(entry.target(), entry.expected())) {
                    makeOwnerExecutable(entry.target());
                    return new CacheInspection(entry.target(), CacheState.VALID);
                }
                if (Files.exists(entry.target(), LinkOption.NOFOLLOW_LINKS)) {
                    return new CacheInspection(entry.target(), CacheState.INVALID);
                }
                return new CacheInspection(entry.target(), CacheState.MISSING);
            }
        } finally {
            jvmLock.unlock();
        }
    }

    public Path install(BuildManifest manifest, TargetPlatform platform, Path cacheRoot) throws IOException {
        CacheEntry entry = cacheEntry(manifest, platform, cacheRoot);
        String expected = entry.expected();
        String assetName = entry.assetName();
        Path directory = entry.directory();
        Path target = entry.target();
        Path lockPath = entry.lockPath();
        URI url = entry.url();
        Files.createDirectories(directory);

        ReentrantLock jvmLock = jvmLock(lockPath);
        jvmLock.lock();
        try {
            try (FileChannel channel = FileChannel.open(
                            lockPath, StandardOpenOption.CREATE, StandardOpenOption.WRITE);
                    FileLock fileLock = channel.lock()) {
                if (!fileLock.isValid()) {
                    throw new IOException("could not lock binary cache entry");
                }
                if (isValidCachedFile(target, expected)) {
                    makeOwnerExecutable(target);
                    log.infoSafely("mc-gost: using cached headless binary at " + target + " (SHA-256 verified)");
                    return target;
                }
                if (Files.exists(target, LinkOption.NOFOLLOW_LINKS)) {
                    log.warnSafely("mc-gost: cached headless binary at " + target
                            + " failed SHA-256 verification; expected " + expected + "; re-downloading");
                    Files.delete(target);
                } else {
                    log.infoSafely("mc-gost: headless binary not found in cache; expected at " + target);
                }
                log.infoSafely("mc-gost: downloading headless binary from " + url + " to " + target);
                Path temp = Files.createTempFile(directory, assetName + ".", ".part");
                boolean installed = false;
                try {
                    DownloadResult result;
                    try {
                        result = downloader.download(
                                url,
                                temp,
                                MAX_BINARY_BYTES,
                                DOWNLOAD_TIMEOUT,
                                new DownloadProgressReporter(log));
                    } catch (IOException e) {
                        throw new IOException(
                                "download failed for " + url + " (expected cached binary at " + target + "): "
                                        + e.getMessage(),
                                e);
                    }
                    if (result == null) {
                        throw new IOException("download returned no result for " + url);
                    }
                    if (result.size() < 0 || result.size() > MAX_BINARY_BYTES) {
                        throw new IOException("downloaded binary exceeds maximum size of " + MAX_BINARY_BYTES + " bytes");
                    }
                    if (!expected.equals(result.sha256())) {
                        throw new ChecksumMismatchException("downloaded binary SHA-256 mismatch for " + url
                                + " (expected " + expected + ", got " + result.sha256() + ")");
                    }
                    long actualSize = Files.size(temp);
                    if (actualSize > MAX_BINARY_BYTES) {
                        throw new IOException("downloaded binary exceeds maximum size of " + MAX_BINARY_BYTES + " bytes");
                    }
                    if (actualSize != result.size()) {
                        throw new IOException("downloaded binary size did not match");
                    }
                    String actualSha = sha256File(temp);
                    if (!expected.equals(actualSha)) {
                        throw new ChecksumMismatchException("downloaded file SHA-256 mismatch for " + url
                                + " (expected " + expected + ", got " + actualSha + ")");
                    }
                    makeOwnerExecutable(temp);
                    try {
                        Files.move(
                                temp,
                                target,
                                StandardCopyOption.ATOMIC_MOVE,
                                StandardCopyOption.REPLACE_EXISTING);
                    } catch (AtomicMoveNotSupportedException e) {
                        throw new IOException("atomic binary install is not supported by this filesystem", e);
                    }
                    installed = true;
                    log.infoSafely("mc-gost: installed verified headless binary at " + target);
                    return target;
                } finally {
                    if (!installed) {
                        try {
                            Files.deleteIfExists(temp);
                        } catch (IOException ignored) {
                            // Best effort cleanup; launch already failed.
                        }
                    }
                }
            }
        } finally {
            jvmLock.unlock();
        }
    }

    private static boolean isValidCachedFile(Path file, String expectedSha) {
        try {
            if (!Files.isRegularFile(file, LinkOption.NOFOLLOW_LINKS)) {
                return false;
            }
            if (Files.size(file) > MAX_BINARY_BYTES) {
                return false;
            }
            return expectedSha.equals(sha256File(file));
        } catch (IOException e) {
            return false;
        }
    }

    private static String sha256File(Path file) throws IOException {
        MessageDigest digest;
        try {
            digest = MessageDigest.getInstance("SHA-256");
        } catch (NoSuchAlgorithmException e) {
            throw new IOException("SHA-256 is unavailable", e);
        }
        byte[] buffer = new byte[64 * 1024];
        try (InputStream in = Files.newInputStream(file)) {
            int read;
            while ((read = in.read(buffer)) != -1) {
                digest.update(buffer, 0, read);
            }
        }
        return Sha256.hex(digest.digest());
    }

    private static void makeOwnerExecutable(Path file) throws IOException {
        PosixFileAttributeView view = Files.getFileAttributeView(
                file, PosixFileAttributeView.class, LinkOption.NOFOLLOW_LINKS);
        if (view == null) {
            return;
        }
        Set<PosixFilePermission> permissions = EnumSet.copyOf(view.readAttributes().permissions());
        permissions.add(PosixFilePermission.OWNER_EXECUTE);
        view.setPermissions(permissions);
    }
}
