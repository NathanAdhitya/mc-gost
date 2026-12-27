package dev.mcgost.mod.release;

import java.util.List;
import java.util.Locale;

/** Supported release platform and its headless artifact name. */
public record TargetPlatform(String os, String arch) {
    public static final String LINUX = "linux";
    public static final String WINDOWS = "windows";
    public static final String DARWIN = "darwin";
    public static final String AMD64 = "amd64";
    public static final String ARM64 = "arm64";

    /** Manifest keys for the six supported headless release platforms, in release order. */
    public static final List<String> MANIFEST_KEYS = List.of(
            LINUX + "." + AMD64,
            LINUX + "." + ARM64,
            WINDOWS + "." + AMD64,
            WINDOWS + "." + ARM64,
            DARWIN + "." + AMD64,
            DARWIN + "." + ARM64);

    public TargetPlatform {
        if (os == null || os.isBlank()) {
            throw new IllegalArgumentException("os is required");
        }
        if (arch == null || arch.isBlank()) {
            throw new IllegalArgumentException("arch is required");
        }
    }

    public static TargetPlatform current() throws UnsupportedPlatformException {
        return detect(System.getProperty("os.name", ""), System.getProperty("os.arch", ""));
    }

    public static TargetPlatform detect(String osName, String osArch) throws UnsupportedPlatformException {
        return new TargetPlatform(detectOs(osName), normalizeArch(osArch));
    }

    static String detectOs(String osName) throws UnsupportedPlatformException {
        String value = osName == null ? "" : osName.toLowerCase(Locale.ROOT);
        if (value.equals("darwin") || value.contains("mac")) {
            return DARWIN;
        }
        if (value.contains("windows")) {
            return WINDOWS;
        }
        if (value.contains("linux")) {
            return LINUX;
        }
        throw new UnsupportedPlatformException("Unsupported operating system: " + osName);
    }

    private static String normalizeArch(String osArch) throws UnsupportedPlatformException {
        String value = osArch == null ? "" : osArch.toLowerCase(Locale.ROOT);
        return switch (value) {
            case "amd64", "x86_64", "x64" -> AMD64;
            case "aarch64", "arm64" -> ARM64;
            default -> throw new UnsupportedPlatformException("Unsupported architecture: " + osArch);
        };
    }

    /** Manifest key in the form {@code <os>.<arch>}. */
    public String key() {
        return os + "." + arch;
    }

    /** Headless release asset name for this platform. */
    public String assetName() {
        String suffix = WINDOWS.equals(os) ? ".exe" : "";
        return "mc-gost-headless-" + os + "-" + arch + suffix;
    }
}
