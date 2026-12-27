package dev.mcgost.mod;

import java.util.HexFormat;
import java.util.regex.Pattern;

/** Shared SHA-256 hex validation and formatting helpers. */
final class Sha256 {
    private static final Pattern HEX_PATTERN = Pattern.compile("[0-9a-f]{64}");

    private Sha256() {}

    static boolean isValidHex(String value) {
        return value != null && HEX_PATTERN.matcher(value).matches();
    }

    static String hex(byte[] digest) {
        return HexFormat.of().formatHex(digest);
    }
}
