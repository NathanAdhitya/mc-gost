package dev.mcgost.mod.launch;

import dev.mcgost.mod.logging.ModLog;
import java.io.ByteArrayOutputStream;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;

/** Bounded forwarder of merged child stdout/stderr lines to the mod logger. */
final class OutputPump {
    static final int MAX_LINE_BYTES = 8 * 1024;
    static final String PREFIX = "[mc-gost] ";

    private OutputPump() {}

    static void pump(InputStream stream, ModLog log) {
        try (InputStream in = stream) {
            byte[] buffer = new byte[4096];
            ByteArrayOutputStream line = new ByteArrayOutputStream(256);
            boolean truncated = false;
            int read;
            while ((read = in.read(buffer)) != -1) {
                for (int i = 0; i < read; i++) {
                    int value = buffer[i] & 0xFF;
                    if (value == '\n') {
                        emit(line, truncated, log);
                        line.reset();
                        truncated = false;
                    } else if (value != '\r') {
                        if (line.size() < MAX_LINE_BYTES) {
                            line.write(value);
                        } else {
                            truncated = true;
                        }
                    }
                }
            }
            if (line.size() > 0 || truncated) {
                emit(line, truncated, log);
            }
        } catch (Throwable t) {
            log.warnSafely("mc-gost: output stream ended with an error", t);
        }
    }

    private static void emit(ByteArrayOutputStream line, boolean truncated, ModLog log) {
        String text = line.toString(StandardCharsets.UTF_8);
        log.infoSafely(PREFIX + text + (truncated ? " [truncated]" : ""));
    }
}
