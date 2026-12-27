package dev.mcgost.mod;

import dev.mcgost.mod.launch.LaunchController;
import dev.mcgost.mod.logging.ModLog;
import dev.mcgost.mod.logging.ModLogs;
import dev.mcgost.mod.logging.StderrLog;
import java.nio.file.Path;

/** Shared Minecraft-free mod entrypoint called by both loader wrappers. */
public final class McGostMod {
    private McGostMod() {}

    public static void start(Path configDir) {
        ModLog log = null;
        try {
            log = ModLogs.slf4j();
            LaunchController controller = LaunchController.createDefault(configDir, log);
            controller.start();
        } catch (Throwable t) {
            if (log != null) {
                log.errorSafely("mc-gost: failed to initialize launcher", t);
            } else {
                StderrLog.write("ERROR", "mc-gost: failed to initialize launcher", t);
            }
        }
    }
}
