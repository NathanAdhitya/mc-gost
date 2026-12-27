package dev.mcgost.mod.logging;

import java.util.Objects;
import org.slf4j.Logger;

/**
 * SLF4J-backed logger. Callers use the safe wrappers on {@link ModLog} so a
 * logging failure falls back to stderr.
 */
final class Slf4jModLog implements ModLog {
    private final Logger logger;

    Slf4jModLog(Logger logger) {
        this.logger = Objects.requireNonNull(logger, "logger");
    }

    @Override
    public void info(String message) {
        logger.info(message);
    }

    @Override
    public void warn(String message) {
        logger.warn(message);
    }

    @Override
    public void warn(String message, Throwable cause) {
        logger.warn(message, cause);
    }

    @Override
    public void error(String message, Throwable cause) {
        logger.error(message, cause);
    }
}
