package dev.mcgost.mod.release;

import java.io.IOException;

/** Embedded manifest is missing, malformed, or contains an unsafe value. */
public class ManifestException extends IOException {
    private static final long serialVersionUID = 1L;

    public ManifestException(String message) {
        super(message);
    }

    public ManifestException(String message, Throwable cause) {
        super(message, cause);
    }
}
