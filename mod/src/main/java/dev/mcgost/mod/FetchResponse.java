package dev.mcgost.mod;

/** Metadata returned by one HTTP request. */
record FetchResponse(int statusCode, String location, long size, String sha256) {}
