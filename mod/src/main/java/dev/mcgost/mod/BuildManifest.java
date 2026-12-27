package dev.mcgost.mod;

import java.io.IOException;
import java.io.InputStream;
import java.io.StringReader;
import java.net.URI;
import java.net.URISyntaxException;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CharsetDecoder;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.util.Collections;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.Properties;
import java.util.Set;
import java.util.regex.Pattern;

/**
 * Build-generated {@code mc-gost-manifest.properties} embedded in the mod JAR.
 * It pins the release tag, GitHub HTTPS base URL, and exactly six headless
 * binary SHA-256 values. User configuration can never change these values.
 */
public final class BuildManifest {
    public static final String RESOURCE_NAME = "mc-gost-manifest.properties";
    public static final int MAX_MANIFEST_BYTES = 16 * 1024;

    private static final List<String> PLATFORM_KEYS =
            List.of("linux.amd64", "linux.arm64", "windows.amd64", "windows.arm64", "darwin.amd64", "darwin.arm64");
    private static final Pattern TAG_PATTERN = Pattern.compile("[A-Za-z0-9][A-Za-z0-9._+-]{0,127}");
    private static final Pattern PART_PATTERN = Pattern.compile("[A-Za-z0-9_.-]+");
    private static final Pattern SHA256_PATTERN = Pattern.compile("[0-9a-f]{64}");

    private final String releaseTag;
    private final String baseUrl;
    private final Map<String, String> checksums;

    private BuildManifest(String releaseTag, String baseUrl, Map<String, String> checksums) {
        this.releaseTag = releaseTag;
        this.baseUrl = baseUrl;
        this.checksums = Collections.unmodifiableMap(new LinkedHashMap<>(checksums));
    }

    public static BuildManifest loadDefault() throws IOException {
        return loadDefault(BuildManifest.class.getClassLoader());
    }

    static BuildManifest loadDefault(ClassLoader loader) throws IOException {
        if (loader == null) {
            throw new ManifestException("class loader is not available");
        }
        InputStream in = loader.getResourceAsStream(RESOURCE_NAME);
        if (in == null) {
            throw new ManifestException("missing embedded " + RESOURCE_NAME);
        }
        byte[] bytes;
        try (InputStream stream = in) {
            bytes = stream.readNBytes(MAX_MANIFEST_BYTES + 1);
        }
        if (bytes.length > MAX_MANIFEST_BYTES) {
            throw new ManifestException("embedded manifest exceeds " + MAX_MANIFEST_BYTES + " bytes");
        }
        return parse(decodeUtf8(bytes));
    }

    static BuildManifest parse(String text) throws IOException {
        if (text == null) {
            throw new ManifestException("manifest is missing");
        }
        if (text.getBytes(StandardCharsets.UTF_8).length > MAX_MANIFEST_BYTES) {
            throw new ManifestException("embedded manifest exceeds " + MAX_MANIFEST_BYTES + " bytes");
        }
        Properties properties = new StrictProperties();
        try (StringReader reader = new StringReader(text)) {
            properties.load(reader);
        } catch (IllegalArgumentException e) {
            throw new ManifestException("invalid manifest syntax: " + e.getMessage(), e);
        }

        Set<String> expected = new java.util.HashSet<>();
        expected.add("releaseTag");
        expected.add("baseUrl");
        for (String key : PLATFORM_KEYS) {
            expected.add("sha256." + key);
        }

        Map<String, String> values = new LinkedHashMap<>();
        for (String key : properties.stringPropertyNames()) {
            if (!expected.contains(key)) {
                throw new ManifestException("unexpected manifest key: " + key);
            }
            values.put(key, properties.getProperty(key).trim());
        }
        for (String key : expected) {
            if (!values.containsKey(key)) {
                throw new ManifestException("missing manifest key: " + key);
            }
        }

        String releaseTag = values.get("releaseTag");
        if (!TAG_PATTERN.matcher(releaseTag).matches()) {
            throw new ManifestException("invalid release tag in manifest");
        }
        String baseUrl = values.get("baseUrl");
        validateBaseUrl(baseUrl, releaseTag);

        Map<String, String> checksums = new LinkedHashMap<>();
        for (String key : PLATFORM_KEYS) {
            String value = values.get("sha256." + key);
            if (!SHA256_PATTERN.matcher(value).matches()) {
                throw new ManifestException("invalid SHA-256 value for " + key);
            }
            checksums.put(key, value);
        }
        return new BuildManifest(releaseTag, baseUrl, checksums);
    }

    private static String decodeUtf8(byte[] bytes) throws ManifestException {
        CharsetDecoder decoder = StandardCharsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT);
        try {
            return decoder.decode(ByteBuffer.wrap(bytes)).toString();
        } catch (CharacterCodingException e) {
            throw new ManifestException("embedded manifest is not valid UTF-8", e);
        }
    }

    private static void validateBaseUrl(String baseUrl, String releaseTag) throws ManifestException {
        URI uri;
        try {
            uri = new URI(baseUrl);
        } catch (URISyntaxException e) {
            throw new ManifestException("invalid manifest base URL", e);
        }
        if (!"https".equalsIgnoreCase(uri.getScheme())) {
            throw new ManifestException("manifest base URL must use HTTPS");
        }
        if (uri.getRawUserInfo() != null) {
            throw new ManifestException("manifest base URL must not contain user info");
        }
        if (uri.getHost() == null || !uri.getHost().equalsIgnoreCase("github.com")) {
            throw new ManifestException("manifest base URL must point to github.com");
        }
        if (uri.getPort() != -1 && uri.getPort() != 443) {
            throw new ManifestException("manifest base URL must use port 443");
        }
        if (uri.getRawQuery() != null || uri.getRawFragment() != null) {
            throw new ManifestException("manifest base URL must not contain a query or fragment");
        }
        String path = uri.getRawPath();
        if (path == null || !path.startsWith("/")) {
            throw new ManifestException("manifest base URL is missing its release path");
        }
        String[] parts = path.substring(1).split("/", -1);
        if (parts.length != 5
                || !PART_PATTERN.matcher(parts[0]).matches()
                || !PART_PATTERN.matcher(parts[1]).matches()
                || !parts[2].equals("releases")
                || !parts[3].equals("download")
                || !parts[4].equals(releaseTag)) {
            throw new ManifestException("manifest base URL is not the pinned GitHub release URL");
        }
    }

    public String releaseTag() {
        return releaseTag;
    }

    public String baseUrl() {
        return baseUrl;
    }

    public Map<String, String> checksums() {
        return checksums;
    }

    public boolean hasPlatform(TargetPlatform platform) {
        return checksums.containsKey(platform.key());
    }

    public String checksum(TargetPlatform platform) {
        return checksums.get(platform.key());
    }

    public URI downloadUrl(TargetPlatform platform) throws IOException {
        if (!checksums.containsKey(platform.key())) {
            throw new ManifestException("manifest has no checksum for platform " + platform.key());
        }
        try {
            return new URI(baseUrl + "/" + platform.assetName());
        } catch (URISyntaxException e) {
            throw new ManifestException("could not build download URL", e);
        }
    }
}
