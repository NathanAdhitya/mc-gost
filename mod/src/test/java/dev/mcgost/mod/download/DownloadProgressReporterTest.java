package dev.mcgost.mod.download;

import dev.mcgost.mod.testing.TestLog;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.concurrent.TimeUnit;
import java.util.concurrent.atomic.AtomicLong;
import org.junit.jupiter.api.Test;

class DownloadProgressReporterTest {
    @Test
    void reportsEveryTenPercentWhenTimeHasNotElapsed() {
        AtomicLong now = new AtomicLong();
        TestLog log = new TestLog();
        DownloadProgressReporter reporter = new DownloadProgressReporter(log, now::get);

        reporter.update(99, 1000);
        assertTrue(log.infos.isEmpty());

        for (long percent = 10; percent <= 100; percent += 10) {
            reporter.update(percent * 10, 1000);
            assertEquals(percent / 10, log.infos.size());
            assertTrue(last(log).contains("download progress: " + percent + "%"), last(log));
            assertTrue(last(log).contains(" / "), last(log));
            reporter.update(percent * 10, 1000);
            assertEquals(percent / 10, log.infos.size());
        }
    }

    @Test
    void reportsEveryTenSecondsWhenPercentHasNotAdvanced() {
        AtomicLong now = new AtomicLong();
        TestLog log = new TestLog();
        DownloadProgressReporter reporter = new DownloadProgressReporter(log, now::get);

        reporter.update(50, 1000);
        now.set(TimeUnit.SECONDS.toNanos(9));
        reporter.update(60, 1000);
        assertTrue(log.infos.isEmpty());

        now.set(TimeUnit.SECONDS.toNanos(10));
        reporter.update(61, 1000);
        assertEquals(1, log.infos.size());
        assertTrue(last(log).contains("6% (61 B / 1000 B)"), last(log));

        now.set(TimeUnit.SECONDS.toNanos(19));
        reporter.update(62, 1000);
        assertEquals(1, log.infos.size());

        now.set(TimeUnit.SECONDS.toNanos(20));
        reporter.update(100, 1000);
        assertEquals(2, log.infos.size());
        assertTrue(last(log).contains("10% (100 B / 1000 B)"), last(log));

        now.set(TimeUnit.SECONDS.toNanos(29));
        reporter.update(101, 1000);
        assertEquals(2, log.infos.size());
    }

    @Test
    void percentThresholdStillWinsAfterATimeReport() {
        AtomicLong now = new AtomicLong();
        TestLog log = new TestLog();
        DownloadProgressReporter reporter = new DownloadProgressReporter(log, now::get);

        now.set(TimeUnit.SECONDS.toNanos(10));
        reporter.update(100, 1000);
        assertEquals(1, log.infos.size());
        assertTrue(last(log).contains("10%"), last(log));

        now.set(TimeUnit.SECONDS.toNanos(11));
        reporter.update(200, 1000);
        assertEquals(2, log.infos.size());
        assertTrue(last(log).contains("20%"), last(log));

        now.set(TimeUnit.SECONDS.toNanos(20));
        reporter.update(210, 1000);
        assertEquals(2, log.infos.size());
        now.set(TimeUnit.SECONDS.toNanos(21));
        reporter.update(220, 1000);
        assertEquals(3, log.infos.size());
        assertTrue(last(log).contains("22%"), last(log));
    }

    @Test
    void unknownTotalReportsBytesEveryTenSeconds() {
        AtomicLong now = new AtomicLong();
        TestLog log = new TestLog();
        DownloadProgressReporter reporter = new DownloadProgressReporter(log, now::get);

        reporter.update(512, -1);
        assertTrue(log.infos.isEmpty());

        now.set(TimeUnit.SECONDS.toNanos(10));
        reporter.update(1024, -1);
        assertEquals(1, log.infos.size());
        assertTrue(last(log).contains("download progress: 1.0 KiB downloaded"), last(log));
        assertFalse(last(log).contains("%"), last(log));

        now.set(TimeUnit.SECONDS.toNanos(19));
        reporter.update(2048, -1);
        assertEquals(1, log.infos.size());

        now.set(TimeUnit.SECONDS.toNanos(20));
        reporter.update(3L * 1024L * 1024L, -1);
        assertEquals(2, log.infos.size());
        assertTrue(last(log).contains("3.0 MiB downloaded"), last(log));
    }

    private static String last(TestLog log) {
        return log.infos.get(log.infos.size() - 1);
    }
}
