package dev.mcgost.mod;

/** Result of a verified streaming download into a caller-provided temp file. */
public record DownloadResult(long size, String sha256) {}
