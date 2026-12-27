package dev.mcgost.mod;

import java.io.IOException;
import java.net.URI;
import java.util.Locale;

/**
 * Restricts downloads to HTTPS GitHub release hosts. Redirects are checked with
 * the same policy at every hop, so an HTTP downgrade or foreign host is
 * rejected before any request is made to it.
 */
public final class DownloadUrlPolicy {
    private static final DownloadUrlPolicy GITHUB_ONLY = new DownloadUrlPolicy();

    private DownloadUrlPolicy() {}

    public static DownloadUrlPolicy githubOnly() {
        return GITHUB_ONLY;
    }

    public void validate(URI uri) throws IOException {
        if (uri == null || !uri.isAbsolute()) {
            throw new IOException("download URL must be absolute");
        }
        if (!"https".equalsIgnoreCase(uri.getScheme())) {
            throw new IOException("download URL must use HTTPS");
        }
        if (uri.getRawUserInfo() != null) {
            throw new IOException("download URL must not contain user info");
        }
        int port = uri.getPort();
        if (port != -1 && port != 443) {
            throw new IOException("download URL must use port 443");
        }
        if (uri.getRawFragment() != null) {
            throw new IOException("download URL must not contain a fragment");
        }
        String host = uri.getHost();
        if (host == null || host.isBlank()) {
            throw new IOException("download URL is missing a host");
        }
        String normalized = host.toLowerCase(Locale.ROOT);
        boolean allowed = normalized.equals("github.com")
                || (normalized.endsWith(".githubusercontent.com")
                        && normalized.length() > ".githubusercontent.com".length());
        if (!allowed) {
            throw new IOException("download host is not an allowed GitHub host: " + host);
        }
    }
}
