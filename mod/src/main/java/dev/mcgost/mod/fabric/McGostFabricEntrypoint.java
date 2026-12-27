package dev.mcgost.mod.fabric;

import dev.mcgost.mod.EntrypointGuard;
import dev.mcgost.mod.McGostMod;
import dev.mcgost.mod.ModLogs;
import net.fabricmc.api.ClientModInitializer;
import net.fabricmc.loader.api.FabricLoader;

/** Thin Fabric loader wrapper around the Minecraft-free launcher core. */
public final class McGostFabricEntrypoint implements ClientModInitializer {
    @Override
    public void onInitializeClient() {
        EntrypointGuard.run(ModLogs.slf4j(), () -> {
            var configDir = FabricLoader.getInstance().getConfigDir();
            McGostMod.start(configDir);
        });
    }
}
