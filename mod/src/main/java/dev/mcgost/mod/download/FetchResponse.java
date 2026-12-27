package dev.mcgost.mod.download;

/** Metadata returned by one HTTP request. */
record FetchResponse(int statusCode, String location, long size, String sha256) {}
