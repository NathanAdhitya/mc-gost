package dev.mcgost.mod.neoforge;

import dev.mcgost.mod.EntrypointGuard;
import dev.mcgost.mod.McGostMod;
import net.neoforged.api.distmarker.Dist;
import net.neoforged.fml.common.Mod;
import net.neoforged.fml.loading.FMLPaths;

/** Thin NeoForge loader wrapper around the Minecraft-free launcher core. */
@Mod(value = "mcgost", dist = Dist.CLIENT)
public final class McGostNeoForgeEntrypoint {
    public McGostNeoForgeEntrypoint() {
        EntrypointGuard.run(() -> {
            var configDir = FMLPaths.CONFIGDIR.get();
            McGostMod.start(configDir);
        });
    }
}
