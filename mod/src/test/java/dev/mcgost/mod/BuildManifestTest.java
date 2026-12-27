package dev.mcgost.mod;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import org.junit.jupiter.api.Test;

class BuildManifestTest {
    private static final String VALID = String.join(
            "\n",
            "releaseTag=v1.2.3",
            "baseUrl=https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3",
            "sha256.linux.amd64=0000000000000000000000000000000000000000000000000000000000000001",
            "sha256.linux.arm64=0000000000000000000000000000000000000000000000000000000000000002",
            "sha256.windows.amd64=0000000000000000000000000000000000000000000000000000000000000003",
            "sha256.windows.arm64=0000000000000000000000000000000000000000000000000000000000000004",
            "sha256.darwin.amd64=0000000000000000000000000000000000000000000000000000000000000005",
            "sha256.darwin.arm64=0000000000000000000000000000000000000000000000000000000000000006",
            "");

    @Test
    void parsesPinnedManifestWithSixHeadlessChecksums() throws Exception {
        BuildManifest manifest = BuildManifest.parse(VALID);

        assertEquals("v1.2.3", manifest.releaseTag());
        assertEquals("https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3", manifest.baseUrl());
        assertEquals(6, manifest.checksums().size());
        assertEquals(6, manifest.checksums().keySet().stream().filter(k -> k.endsWith(".amd64") || k.endsWith(".arm64")).count());
        assertFalse(manifest.checksums().keySet().stream().anyMatch(k -> k.contains("desktop")));
        assertEquals("0000000000000000000000000000000000000000000000000000000000000003",
                manifest.checksum(TargetPlatform.detect("Windows", "amd64")));
        assertEquals(
                "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-windows-amd64.exe",
                manifest.downloadUrl(TargetPlatform.detect("Windows", "amd64")).toString());
        assertEquals(
                "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-darwin-arm64",
                manifest.downloadUrl(TargetPlatform.detect("Mac OS X", "aarch64")).toString());
    }

    @Test
    void loadsEmbeddedTestFixtureFromClasspath() throws Exception {
        BuildManifest manifest = BuildManifest.loadDefault();
        assertEquals("v1.2.3", manifest.releaseTag());
        assertEquals(6, manifest.checksums().size());
        assertTrue(manifest.hasPlatform(TargetPlatform.detect("Linux", "x86_64")));
    }

    @Test
    void rejectsMissingOrUnknownKeysIncludingDesktopKeys() {
        String missing = VALID.replace("sha256.darwin.arm64=0000000000000000000000000000000000000000000000000000000000000006\n", "");
        assertThrows(ManifestException.class, () -> BuildManifest.parse(missing));

        String unknown = VALID + "sha256.desktop.linux.amd64=0000000000000000000000000000000000000000000000000000000000000007\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(unknown));

        String extra = VALID + "other=value\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(extra));

        String duplicate = VALID + "releaseTag=v1.2.3\n";
        assertThrows(ManifestException.class, () -> BuildManifest.parse(duplicate));
    }

    @Test
    void rejectsInvalidChecksums() {
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace("sha256.linux.amd64=0000000000000000000000000000000000000000000000000000000000000001",
                        "sha256.linux.amd64=1234")));
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace("sha256.linux.amd64=0000000000000000000000000000000000000000000000000000000000000001",
                        "sha256.linux.amd64=AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")));
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace("sha256.linux.amd64=0000000000000000000000000000000000000000000000000000000000000001",
                        "sha256.linux.amd64=zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz")));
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
            String text = VALID.replace(
                    "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3", url);
            assertThrows(ManifestException.class, () -> BuildManifest.parse(text), url);
        }
    }

    @Test
    void rejectsInvalidReleaseTags() {
        assertThrows(ManifestException.class,
                () -> BuildManifest.parse(VALID.replace("releaseTag=v1.2.3", "releaseTag=../v1.2.3")));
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
