package dev.mcgost.mod.config;

/** How the mod handles a missing or unverified cached headless binary. */
public enum MissingBinaryAction {
    /** Log an actionable notice and skip launch without downloading. */
    ASK,
    /** Download, verify, install, and launch automatically. */
    ALLOW,
    /** Skip launch without downloading or logging the detailed notice. */
    DENY
}
