package dev.mcgost.mod;

import java.io.IOException;
import java.nio.file.Path;

/** Starts the headless process with its stdin pipe kept open. */
final class HeadlessProcess {
    private HeadlessProcess() {}

    static Process start(Path binary, ModConfig config) throws IOException {
        ProcessBuilder builder = new ProcessBuilder(config.commandLine(binary));
        builder.redirectErrorStream(true);
        return builder.start();
    }
}
