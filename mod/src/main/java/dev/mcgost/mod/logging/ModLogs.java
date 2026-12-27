package dev.mcgost.mod.logging;

import org.slf4j.LoggerFactory;

/** Creates the production logger and provides the stderr fallback path. */
public final class ModLogs {
    private static final String LOGGER_NAME = "mc-gost";

    private ModLogs() {}

    public static ModLog slf4j() {
        try {
            return new Slf4jModLog(LoggerFactory.getLogger(LOGGER_NAME));
        } catch (Throwable t) {
            StderrLog.write("ERROR", "mc-gost: could not initialize SLF4J logging", t);
            return StderrLog.instance();
        }
    }
}
