package dev.mcgost.mod.release;

import java.io.IOException;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.util.Map;

/** Resolves the per-user cache directory used for verified binaries. */
public final class CachePaths {
    private CachePaths() {}

    public static Path userCacheDir() throws IOException {
        return userCacheDir(System.getProperty("os.name", ""), System.getProperty("user.home", ""), System.getenv());
    }

    static Path userCacheDir(String osName, String userHome, Map<String, String> env) throws IOException {
        if (userHome == null || userHome.isBlank()) {
            throw new IOException("user home directory is not set");
        }
        String os = TargetPlatform.detectOs(osName);
        if (TargetPlatform.WINDOWS.equals(os)) {
            Path localAppData = absoluteEnvPath(env, "LOCALAPPDATA");
            return localAppData != null ? localAppData : Paths.get(userHome, "AppData", "Local");
        }
        if (TargetPlatform.DARWIN.equals(os)) {
            return Paths.get(userHome, "Library", "Caches");
        }
        if (TargetPlatform.LINUX.equals(os)) {
            Path xdgCacheHome = absoluteEnvPath(env, "XDG_CACHE_HOME");
            return xdgCacheHome != null ? xdgCacheHome : Paths.get(userHome, ".cache");
        }
        throw new UnsupportedPlatformException("Unsupported operating system: " + osName);
    }

    private static Path absoluteEnvPath(Map<String, String> env, String name) {
        String value = env.get(name);
        if (value == null || value.isBlank()) {
            return null;
        }
        Path path = Paths.get(value);
        return path.isAbsolute() ? path : null;
    }
}
