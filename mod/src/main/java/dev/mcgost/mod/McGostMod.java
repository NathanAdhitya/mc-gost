package dev.mcgost.mod;

import java.nio.file.Path;

/** Shared Minecraft-free mod entrypoint called by both loader wrappers. */
public final class McGostMod {
    private McGostMod() {}

    public static void start(Path configDir) {
        ModLog log = ModLogs.slf4j();
        try {
            LaunchController controller = LaunchController.createDefault(configDir, log);
            controller.start();
        } catch (Throwable t) {
            log.errorSafely("mc-gost: failed to initialize launcher", t);
        }
    }
}
