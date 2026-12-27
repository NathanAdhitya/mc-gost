package dev.mcgost.mod.release;

import java.io.IOException;

/** The current OS/architecture has no release binary. */
public class UnsupportedPlatformException extends IOException {
    private static final long serialVersionUID = 1L;

    public UnsupportedPlatformException(String message) {
        super(message);
    }
}
