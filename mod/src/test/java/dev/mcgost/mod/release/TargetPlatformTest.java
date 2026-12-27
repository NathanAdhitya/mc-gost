package dev.mcgost.mod.release;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.file.Path;
import java.util.Map;
import org.junit.jupiter.api.Test;

class TargetPlatformTest {
    @Test
    void detectsReleasePlatformsAndArtifactNames() throws Exception {
        TargetPlatform linux = TargetPlatform.detect("Linux", "amd64");
        assertEquals("linux.amd64", linux.key());
        assertEquals("mc-gost-headless-linux-amd64", linux.assetName());

        TargetPlatform linuxX64 = TargetPlatform.detect("Linux", "x86_64");
        assertEquals("linux.amd64", linuxX64.key());

        TargetPlatform linuxArm = TargetPlatform.detect("Linux", "aarch64");
        assertEquals("linux.arm64", linuxArm.key());
        assertEquals("mc-gost-headless-linux-arm64", linuxArm.assetName());

        TargetPlatform windows = TargetPlatform.detect("Windows 11", "amd64");
        assertEquals("windows.amd64", windows.key());
        assertEquals("mc-gost-headless-windows-amd64.exe", windows.assetName());

        TargetPlatform windowsArm = TargetPlatform.detect("Windows 10", "aarch64");
        assertEquals("windows.arm64", windowsArm.key());
        assertEquals("mc-gost-headless-windows-arm64.exe", windowsArm.assetName());

        TargetPlatform macArm = TargetPlatform.detect("Mac OS X", "aarch64");
        assertEquals("darwin.arm64", macArm.key());
        assertEquals("mc-gost-headless-darwin-arm64", macArm.assetName());

        TargetPlatform mac = TargetPlatform.detect("Darwin", "x86_64");
        assertEquals("darwin.amd64", mac.key());
        assertEquals("mc-gost-headless-darwin-amd64", mac.assetName());
    }

    @Test
    void artifactNamesAreAlwaysHeadlessOnly() throws Exception {
        for (String osName : new String[] {"Linux", "Windows 11", "Mac OS X"}) {
            for (String arch : new String[] {"amd64", "aarch64"}) {
                TargetPlatform platform = TargetPlatform.detect(osName, arch);
                assertTrue(platform.assetName().startsWith("mc-gost-headless-"));
                assertFalse(platform.assetName().contains("desktop"));
            }
        }
    }

    @Test
    void rejectsUnsupportedOperatingSystems() {
        UnsupportedPlatformException error = assertThrows(
                UnsupportedPlatformException.class, () -> TargetPlatform.detect("FreeBSD", "amd64"));
        assertTrue(error.getMessage().contains("FreeBSD"));
        assertThrows(UnsupportedPlatformException.class, () -> TargetPlatform.detect("", "amd64"));
    }

    @Test
    void rejectsUnsupportedArchitectures() {
        for (String arch : new String[] {"x86", "i386", "ppc64le", "riscv64", "", "arm"}) {
            UnsupportedPlatformException error = assertThrows(
                    UnsupportedPlatformException.class, () -> TargetPlatform.detect("Linux", arch));
            assertTrue(error.getMessage().contains("Unsupported architecture"));
        }
    }

    @Test
    void resolvesUserCacheDirectories() throws Exception {
        assertEquals(
                Path.of("/home/tester/.cache"),
                CachePaths.userCacheDir("Linux", "/home/tester", Map.of()));
        assertEquals(
                Path.of("/var/cache/tester"),
                CachePaths.userCacheDir(
                        "Linux", "/home/tester", Map.of("XDG_CACHE_HOME", "/var/cache/tester")));
        assertEquals(
                Path.of("/home/tester/.cache"),
                CachePaths.userCacheDir("Linux", "/home/tester", Map.of("XDG_CACHE_HOME", "relative")));
        assertEquals(
                Path.of("/home/tester/Library/Caches"),
                CachePaths.userCacheDir("Mac OS X", "/home/tester", Map.of()));
        assertEquals(
                Path.of("/home/tester/Library/Caches"),
                CachePaths.userCacheDir(
                        "Darwin", "/home/tester", Map.of("LOCALAPPDATA", "C:/Users/other/AppData/Local")));
        String localAppData = Path.of(System.getProperty("java.io.tmpdir"))
                .toAbsolutePath()
                .resolve("mc-gost-localappdata-test")
                .toString();
        assertEquals(
                Path.of(localAppData),
                CachePaths.userCacheDir(
                        "Windows 11", "/home/tester", Map.of("LOCALAPPDATA", localAppData)));
        assertEquals(
                Path.of("/home/tester/AppData/Local"),
                CachePaths.userCacheDir(
                        "Windows 11", "/home/tester", Map.of("LOCALAPPDATA", "relative")));
        assertEquals(
                Path.of("C:/Users/tester/AppData/Local"),
                CachePaths.userCacheDir(
                        "Windows 11", "C:/Users/tester", Map.of("LOCALAPPDATA", "C:/Users/tester/AppData/Local")));
        assertEquals(
                Path.of("C:/Users/tester/AppData/Local"),
                CachePaths.userCacheDir("Windows 11", "C:/Users/tester", Map.of()));
        assertThrows(IOException.class, () -> CachePaths.userCacheDir("Linux", "", Map.of()));
    }

    @Test
    void rejectsUnknownOperatingSystemInCachePaths() {
        UnsupportedPlatformException error = assertThrows(
                UnsupportedPlatformException.class,
                () -> CachePaths.userCacheDir("FreeBSD", "/home/tester", Map.of()));
        assertTrue(error.getMessage().contains("FreeBSD"));
        assertThrows(IOException.class, () -> CachePaths.userCacheDir("", "/home/tester", Map.of()));
    }
}
