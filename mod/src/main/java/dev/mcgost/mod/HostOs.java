package dev.mcgost.mod;

import java.util.Locale;

/** Shared classification of supported host operating systems. */
enum HostOs {
    LINUX(TargetPlatform.LINUX),
    WINDOWS(TargetPlatform.WINDOWS),
    DARWIN(TargetPlatform.DARWIN);

    private final String id;

    HostOs(String id) {
        this.id = id;
    }

    String id() {
        return id;
    }

    static HostOs detect(String osName) throws UnsupportedPlatformException {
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
}
