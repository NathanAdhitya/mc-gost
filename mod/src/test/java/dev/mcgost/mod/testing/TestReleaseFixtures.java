package dev.mcgost.mod.testing;

import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.TargetPlatform;
import dev.mcgost.mod.util.Sha256;
import java.io.IOException;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.util.ArrayList;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;

/** Shared test fixture builder for release manifests, platforms, and hashes. */
public final class TestReleaseFixtures {
    public static final String RELEASE_TAG = "v1.2.3";
    public static final String BASE_URL =
            "https://github.com/NathanAdhitya/mc-gost/releases/download/" + RELEASE_TAG;
    public static final String ZERO_SHA256 = "0".repeat(64);

    public static final TargetPlatform LINUX_AMD64 = new TargetPlatform(TargetPlatform.LINUX, TargetPlatform.AMD64);
    public static final TargetPlatform LINUX_ARM64 = new TargetPlatform(TargetPlatform.LINUX, TargetPlatform.ARM64);
    public static final TargetPlatform WINDOWS_AMD64 = new TargetPlatform(TargetPlatform.WINDOWS, TargetPlatform.AMD64);
    public static final TargetPlatform WINDOWS_ARM64 = new TargetPlatform(TargetPlatform.WINDOWS, TargetPlatform.ARM64);
    public static final TargetPlatform DARWIN_AMD64 = new TargetPlatform(TargetPlatform.DARWIN, TargetPlatform.AMD64);
    public static final TargetPlatform DARWIN_ARM64 = new TargetPlatform(TargetPlatform.DARWIN, TargetPlatform.ARM64);

    private static final Map<String, String> DEFAULT_CHECKSUMS = createDefaultChecksums();

    private TestReleaseFixtures() {}

    public static Map<String, String> defaultChecksums() {
        return DEFAULT_CHECKSUMS;
    }

    public static String defaultChecksum(String platformKey) {
        String checksum = DEFAULT_CHECKSUMS.get(platformKey);
        if (checksum == null) {
            throw new IllegalArgumentException("unknown platform key: " + platformKey);
        }
        return checksum;
    }

    public static String manifestText() {
        return manifestText(RELEASE_TAG, DEFAULT_CHECKSUMS);
    }

    public static String manifestText(String releaseTag) {
        return manifestText(releaseTag, DEFAULT_CHECKSUMS);
    }

    public static String manifestText(String releaseTag, Map<String, String> checksums) {
        List<String> lines = new ArrayList<>();
        lines.add("releaseTag=" + releaseTag);
        lines.add("baseUrl=https://github.com/NathanAdhitya/mc-gost/releases/download/" + releaseTag);
        for (String key : TargetPlatform.MANIFEST_KEYS) {
            String checksum = checksums.getOrDefault(key, ZERO_SHA256);
            lines.add("sha256." + key + "=" + checksum);
        }
        return String.join("\n", lines) + "\n";
    }

    public static BuildManifest manifest() throws IOException {
        return BuildManifest.parse(manifestText());
    }

    public static BuildManifest manifestWithChecksum(TargetPlatform platform, String sha256) throws IOException {
        Map<String, String> checksums = new LinkedHashMap<>(DEFAULT_CHECKSUMS);
        checksums.put(platform.key(), sha256);
        return BuildManifest.parse(manifestText(RELEASE_TAG, checksums));
    }

    public static URI startUrl() {
        return assetUrl(LINUX_AMD64);
    }

    public static URI assetUrl(TargetPlatform platform) {
        return URI.create(BASE_URL + "/" + platform.assetName());
    }

    public static Path cacheBinaryPath(Path cacheRoot, BuildManifest manifest, TargetPlatform platform) {
        return cacheRoot.resolve("mc-gost")
                .resolve(manifest.releaseTag())
                .resolve(manifest.checksum(platform))
                .resolve(platform.assetName());
    }

    public static String sha256Hex(String text) {
        return sha256Hex(text.getBytes(StandardCharsets.UTF_8));
    }

    public static String sha256Hex(byte[] data) {
        MessageDigest digest = Sha256.newDigest();
        return Sha256.hex(digest.digest(data));
    }

    private static Map<String, String> createDefaultChecksums() {
        Map<String, String> checksums = new LinkedHashMap<>();
        int index = 1;
        for (String key : TargetPlatform.MANIFEST_KEYS) {
            checksums.put(key, "0".repeat(63) + index);
            index++;
        }
        return Collections.unmodifiableMap(checksums);
    }
}
