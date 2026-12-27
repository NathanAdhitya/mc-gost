package dev.mcgost.mod.install;

import java.io.IOException;

/** A downloaded or cached binary did not match its baked SHA-256 value. */
public class ChecksumMismatchException extends IOException {
    private static final long serialVersionUID = 1L;

    public ChecksumMismatchException(String message) {
        super(message);
    }
}
