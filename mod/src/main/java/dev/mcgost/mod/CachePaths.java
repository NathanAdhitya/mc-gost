package dev.mcgost.mod;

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
        HostOs os = HostOs.detect(osName);
        return switch (os) {
            case WINDOWS -> {
                String localAppData = env.get("LOCALAPPDATA");
                if (localAppData != null && !localAppData.isBlank()) {
                    Path localPath = Paths.get(localAppData);
                    if (localPath.isAbsolute()) {
                        yield localPath;
                    }
                }
                yield Paths.get(userHome, "AppData", "Local");
            }
            case DARWIN -> Paths.get(userHome, "Library", "Caches");
            case LINUX -> {
                String xdgCacheHome = env.get("XDG_CACHE_HOME");
                if (xdgCacheHome != null && !xdgCacheHome.isBlank()) {
                    Path xdgPath = Paths.get(xdgCacheHome);
                    if (xdgPath.isAbsolute()) {
                        yield xdgPath;
                    }
                }
                yield Paths.get(userHome, ".cache");
            }
        };
    }
}
