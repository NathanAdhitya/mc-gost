package dev.mcgost.mod.config;

import java.io.IOException;

/** Configuration error that disables the launch for the current session. */
public class ModConfigException extends IOException {
    private static final long serialVersionUID = 1L;

    public ModConfigException(String message) {
        super(message);
    }

    public ModConfigException(String message, Throwable cause) {
        super(message, cause);
    }
}
