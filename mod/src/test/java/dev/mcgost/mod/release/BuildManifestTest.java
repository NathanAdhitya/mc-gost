package dev.mcgost.mod.release;

import dev.mcgost.mod.testing.TestReleaseFixtures;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class BuildManifestTest {
    private static final String VALID = TestReleaseFixtures.manifestText();

    @Test
    void parsesPinnedManifestWithSixHeadlessChecksums() throws Exception {
        BuildManifest manifest = BuildManifest.parse(VALID);

        assertEquals(TestReleaseFixtures.RELEASE_TAG, manifest.releaseTag());
        assertEquals(TestReleaseFixtures.BASE_URL, manifest.baseUrl());
        assertEquals(6, manifest.checksums().size());
        assertEquals(6, manifest.checksums().keySet().stream().filter(k -> k.endsWith(".amd64") || k.endsWith(".arm64")).count());
        assertFalse(manifest.checksums().keySet().stream().anyMatch(k -> k.contains("desktop")));
        assertEquals(
                TestReleaseFixtures.defaultChecksum(TestReleaseFixtures.WINDOWS_AMD64.key()),
                manifest.checksum(TargetPlatform.detect("Windows", "amd64")));
        assertEquals(
                TestReleaseFixtures.assetUrl(TestReleaseFixtures.WINDOWS_AMD64).toString(),
                manifest.downloadUrl(TargetPlatform.detect("Windows", "amd64")).toString());
        assertEquals(
                TestReleaseFixtures.assetUrl(TestReleaseFixtures.DARWIN_ARM64).toString(),
                manifest.downloadUrl(TargetPlatform.detect("Mac OS X", "aarch64")).toString());
    }

    @Test
    void loadsEmbeddedTestFixtureFromClasspath() throws Exception {
        BuildManifest manifest = BuildManifest.loadDefault();
        assertEquals(TestReleaseFixtures.RELEASE_TAG, manifest.releaseTag());
        assertEquals(TestReleaseFixtures.defaultChecksums(), manifest.checksums());
        assertEquals(6, manifest.checksums().size());
        assertTrue(manifest.hasPlatform(TargetPlatform.detect("Linux", "x86_64")));
    }

    @Test
    void rejectsMissingOrUnknownKeysIncludingDesktopKeys() {
        String missing = VALID.replace(
                "sha256.darwin.arm64="
                        + TestReleaseFixtures.defaultChecksum(TestReleaseFixtures.DARWIN_ARM64.key())
                        + "\n",
                "");
        assertThrows(ManifestException.class, () -> BuildManifest.parse(missing));

        String unknown = VALID + "sha256.desktop.linux.amd64="
                + TestReleaseFixtures.defaultChecksum(TestReleaseFixtures.LINUX_AMD64.key()) + "\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(unknown));

        String extra = VALID + "other=value\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(extra));

        String duplicate = VALID + "releaseTag=" + TestReleaseFixtures.RELEASE_TAG + "\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(duplicate));
    }

    @Test
    void rejectsInvalidChecksums() {
        String linuxKey = "sha256.linux.amd64=" + TestReleaseFixtures.defaultChecksum(TestReleaseFixtures.LINUX_AMD64.key());
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace(linuxKey, "sha256.linux.amd64=1234")));
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace(linuxKey, "sha256.linux.amd64=" + "A".repeat(64))));
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace(linuxKey, "sha256.linux.amd64=" + "z".repeat(64))));
    }

    @Test
    void rejectsUnsafeOrMismatchedBaseUrls() {
        String[] badUrls = {
            "http://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "https://evil.example/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "https://github.com.evil.example/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "https://user@github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "https://github.com:8443/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "https://github.com/NathanAdhitya/mc-gost/releases/download/v9.9.9",
            "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3?x=1",
            "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3#x",
            "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/",
        };
        for (String url : badUrls) {
            String text = VALID.replace(TestReleaseFixtures.BASE_URL, url);
            assertThrows(ManifestException.class, () -> BuildManifest.parse(text), url);
        }
    }

    @Test
    void rejectsInvalidReleaseTags() {
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace(
                        "releaseTag=" + TestReleaseFixtures.RELEASE_TAG, "releaseTag=../v1.2.3")));
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replaceAll("(?m)^releaseTag=.*$", "releaseTag=")));
    }

    @Test
    void boundsManifestSize() {
        String oversized = VALID + "#".repeat(BuildManifest.MAX_MANIFEST_BYTES);
        assertThrows(ManifestException.class, () -> BuildManifest.parse(oversized));
    }

    @Test
    void checksumMapIsUnmodifiable() throws Exception {
        BuildManifest manifest = BuildManifest.parse(VALID);
        assertThrows(UnsupportedOperationException.class, () -> manifest.checksums().put("x", "y"));
    }
}
