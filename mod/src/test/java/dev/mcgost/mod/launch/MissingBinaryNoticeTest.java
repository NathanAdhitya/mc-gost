package dev.mcgost.mod.launch;

import dev.mcgost.mod.install.BinaryInstaller;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.TargetPlatform;
import dev.mcgost.mod.testing.TestLog;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.file.Path;
import java.time.Duration;
import java.util.ArrayList;
import java.util.List;
import java.util.concurrent.atomic.AtomicInteger;
import org.junit.jupiter.api.Test;

class MissingBinaryNoticeTest {
    private static final TargetPlatform LINUX = new TargetPlatform("linux", "amd64");
    private static final String EXPECTED_SHA = "a".repeat(64);
    private static final Path TARGET =
            Path.of("/cache/mc-gost/v1.2.3", EXPECTED_SHA, "mc-gost-headless-linux-amd64");
    private static final Path CONFIG = Path.of("/game/config/mc-gost.properties");
    private static final String URL =
            "https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3/mc-gost-headless-linux-amd64";

    @Test
    void noticeIncludesPathChecksumLinkAndConfigInstructions() throws Exception {
        MissingBinaryNotice missing = notice(BinaryInstaller.CacheState.MISSING, 5, Duration.ofSeconds(60), millis -> {});
        String text = missing.text();

        assertTrue(text.contains("not found in cache"));
        assertTrue(text.contains("Path: " + TARGET));
        assertTrue(text.contains("Expected SHA-256: " + EXPECTED_SHA));
        assertTrue(text.contains("Download: " + URL));
        assertTrue(text.contains("missingBinary=ask"));
        assertTrue(text.contains("missingBinary=allow"));
        assertTrue(text.contains(CONFIG.toString()));
        assertTrue(text.contains("missingBinary=deny"));
        assertTrue(text.lines().count() > 5);

        MissingBinaryNotice invalid =
                notice(BinaryInstaller.CacheState.INVALID, 5, Duration.ofSeconds(60), millis -> {});
        assertTrue(invalid.text().contains("failed SHA-256 verification"));
        assertTrue(invalid.text().contains("Expected SHA-256: " + EXPECTED_SHA));
    }

    @Test
    void logsFiveTimesWithSixtySecondDelayBetweenSends() throws Exception {
        List<Long> sleeps = new ArrayList<>();
        MissingBinaryNotice notice = notice(
                BinaryInstaller.CacheState.MISSING, 5, Duration.ofSeconds(60), sleeps::add);
        TestLog log = new TestLog();

        notice.logRepeated(log);

        assertEquals(5, log.warns.size());
        assertEquals(List.of(60_000L, 60_000L, 60_000L, 60_000L), sleeps);
        for (String message : log.warns) {
            assertEquals(notice.text(), message);
        }
    }

    @Test
    void defaultScheduleIsFiveSendsSixtySecondsApart() throws Exception {
        assertEquals(5, MissingBinaryNotice.DEFAULT_REPEATS);
        assertEquals(Duration.ofSeconds(60), MissingBinaryNotice.DEFAULT_INTERVAL);

        MissingBinaryNotice notice = new MissingBinaryNotice(
                manifest(),
                LINUX,
                new BinaryInstaller.CacheInspection(TARGET, BinaryInstaller.CacheState.MISSING),
                CONFIG);

        assertEquals(5, notice.repeats());
        assertEquals(60_000L, notice.intervalMillis());
    }

    @Test
    void interruptionStopsRemainingSends() throws Exception {
        AtomicInteger sleeps = new AtomicInteger();
        MissingBinaryNotice notice = notice(BinaryInstaller.CacheState.MISSING, 5, Duration.ofSeconds(60), millis -> {
            sleeps.incrementAndGet();
            throw new InterruptedException("shutdown");
        });
        TestLog log = new TestLog();

        assertThrows(InterruptedException.class, () -> notice.logRepeated(log));

        assertEquals(1, log.warns.size());
        assertEquals(1, sleeps.get());
    }

    @Test
    void rejectsAlreadyValidInspection() throws Exception {
        assertThrows(
                IllegalArgumentException.class,
                () -> notice(BinaryInstaller.CacheState.VALID, 5, Duration.ofSeconds(60), millis -> {}));
    }

    private static MissingBinaryNotice notice(
            BinaryInstaller.CacheState state, int repeats, Duration interval, MissingBinaryNotice.Sleeper sleeper)
            throws IOException {
        return new MissingBinaryNotice(
                manifest(),
                LINUX,
                new BinaryInstaller.CacheInspection(TARGET, state),
                CONFIG,
                repeats,
                interval,
                sleeper);
    }

    private static BuildManifest manifest() throws IOException {
        String zero = "0".repeat(64);
        String text = String.join(
                "\n",
                "releaseTag=v1.2.3",
                "baseUrl=https://github.com/NathanAdhitya/mc-gost/releases/download/v1.2.3",
                "sha256.linux.amd64=" + EXPECTED_SHA,
                "sha256.linux.arm64=" + zero,
                "sha256.windows.amd64=" + zero,
                "sha256.windows.arm64=" + zero,
                "sha256.darwin.amd64=" + zero,
                "sha256.darwin.arm64=" + zero,
                "");
        return BuildManifest.parse(text);
    }
}
