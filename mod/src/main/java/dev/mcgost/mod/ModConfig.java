package dev.mcgost.mod;

import java.io.IOException;
import java.io.InputStream;
import java.io.StringReader;
import java.nio.ByteBuffer;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.CharsetDecoder;
import java.nio.charset.CodingErrorAction;
import java.nio.charset.StandardCharsets;
import java.nio.file.FileAlreadyExistsException;
import java.nio.file.Files;
import java.nio.file.LinkOption;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;
import java.util.ArrayList;
import java.util.Collections;
import java.util.HashMap;
import java.util.HashSet;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Properties;
import java.util.Set;

/**
 * Parses {@code config/mc-gost.properties}. The file is bounded, strict UTF-8,
 * and created with safe defaults on first launch. Only explicitly-set override
 * values are serialized into the headless {@code --overrides} JSON.
 */
public final class ModConfig {
    public static final String FILE_NAME = "mc-gost.properties";
    public static final int MAX_FILE_BYTES = 64 * 1024;
    public static final int DEFAULT_LISTEN_PORT = 25565;

    // Keys must match overridesWire in internal/config/overrides.go.
    private static final List<String> OVERRIDE_KEYS =
            List.of("mtu", "sndwnd", "rcvwnd", "nodelay", "interval", "resend", "nc", "acknodelay", "dscp");
    public static final String DEFAULT_CONTENT = defaultContent();
    private static final Set<String> KNOWN_KEYS = knownKeys();

    private static String defaultContent() {
        StringBuilder out = new StringBuilder("enabled=true\nmissingBinary=ask\n\nheadless.listenPort=");
        out.append(DEFAULT_LISTEN_PORT).append("\nheadless.dnsFilterCheck=true\n");
        for (String key : OVERRIDE_KEYS) {
            out.append("headless.").append(key).append("=\n");
        }
        return out.toString();
    }

    private static Set<String> knownKeys() {
        Set<String> keys = new HashSet<>();
        keys.add("enabled");
        keys.add("missingBinary");
        keys.add("headless.listenPort");
        keys.add("headless.dnsFilterCheck");
        for (String key : OVERRIDE_KEYS) {
            keys.add("headless." + key);
        }
        return Set.copyOf(keys);
    }

    private final boolean enabled;
    private final MissingBinaryAction missingBinary;
    private final int listenPort;
    private final boolean dnsFilterCheck;
    private final Map<String, Object> overrides;
    private final String overridesJson;

    private ModConfig(
            boolean enabled,
            MissingBinaryAction missingBinary,
            int listenPort,
            boolean dnsFilterCheck,
            Map<String, Object> overrides) {
        this.enabled = enabled;
        this.missingBinary = missingBinary;
        this.listenPort = listenPort;
        this.dnsFilterCheck = dnsFilterCheck;
        this.overrides = Collections.unmodifiableMap(new LinkedHashMap<>(overrides));
        this.overridesJson = serializeOverrides(overrides);
    }

    /**
     * Loads the config, creating the file with defaults when it does not exist.
     */
    public static ModConfig loadOrCreate(Path configDir) throws IOException {
        if (configDir == null) {
            throw new ModConfigException("config directory is not set");
        }
        Files.createDirectories(configDir);
        Path file = configDir.resolve(FILE_NAME);
        if (!Files.exists(file, LinkOption.NOFOLLOW_LINKS)) {
            try {
                Files.writeString(
                        file,
                        DEFAULT_CONTENT,
                        StandardCharsets.UTF_8,
                        StandardOpenOption.CREATE_NEW,
                        StandardOpenOption.WRITE);
            } catch (FileAlreadyExistsException ignored) {
                // Another launch created it first; read and validate it below.
            }
        }
        if (!Files.isRegularFile(file, LinkOption.NOFOLLOW_LINKS)) {
            throw new ModConfigException("config path is not a regular file: " + file);
        }
        byte[] bytes;
        try (InputStream in = Files.newInputStream(file)) {
            bytes = in.readNBytes(MAX_FILE_BYTES + 1);
        }
        if (bytes.length > MAX_FILE_BYTES) {
            throw new ModConfigException("config file exceeds " + MAX_FILE_BYTES + " bytes");
        }
        return parse(decodeUtf8(bytes));
    }

    /** Parses config text that the caller has already bounded. */
    public static ModConfig parse(String text) throws IOException {
        if (text == null) {
            throw new ModConfigException("config is missing");
        }
        if (text.getBytes(StandardCharsets.UTF_8).length > MAX_FILE_BYTES) {
            throw new ModConfigException("config file exceeds " + MAX_FILE_BYTES + " bytes");
        }
        if (!text.isEmpty() && text.charAt(0) == '\uFEFF') {
            text = text.substring(1);
        }
        Properties properties = new StrictProperties();
        try (StringReader reader = new StringReader(text)) {
            properties.load(reader);
        } catch (IllegalArgumentException e) {
            throw new ModConfigException("invalid properties syntax: " + e.getMessage(), e);
        }

        Map<String, String> values = new HashMap<>();
        for (String key : properties.stringPropertyNames()) {
            if (!KNOWN_KEYS.contains(key)) {
                throw new ModConfigException("unknown config key: " + key);
            }
            values.put(key, properties.getProperty(key));
        }

        boolean enabled = true;
        if (values.containsKey("enabled")) {
            enabled = parseBoolean("enabled", values.get("enabled"));
        }

        MissingBinaryAction missingBinary = MissingBinaryAction.ASK;
        if (values.containsKey("missingBinary")) {
            missingBinary = parseMissingBinary(values.get("missingBinary"));
        }

        int listenPort = DEFAULT_LISTEN_PORT;
        if (values.containsKey("headless.listenPort")) {
            listenPort = parseListenPort(values.get("headless.listenPort"));
        }

        boolean dnsFilterCheck = true;
        if (values.containsKey("headless.dnsFilterCheck")) {
            String raw = values.get("headless.dnsFilterCheck");
            String value = raw == null ? "" : raw.trim();
            if (!value.isEmpty()) {
                dnsFilterCheck = parseBoolean("headless.dnsFilterCheck", value);
            }
        }

        Map<String, Object> overrides = new LinkedHashMap<>();
        for (String key : OVERRIDE_KEYS) {
            String property = "headless." + key;
            if (!values.containsKey(property)) {
                continue;
            }
            String raw = values.get(property);
            String value = raw == null ? "" : raw.trim();
            if (value.isEmpty()) {
                continue;
            }
            if (key.equals("acknodelay")) {
                overrides.put(key, parseBoolean(property, value));
            } else {
                overrides.put(key, parseLong(property, value));
            }
        }
        return new ModConfig(enabled, missingBinary, listenPort, dnsFilterCheck, overrides);
    }

    private static String decodeUtf8(byte[] bytes) throws ModConfigException {
        CharsetDecoder decoder = StandardCharsets.UTF_8.newDecoder()
                .onMalformedInput(CodingErrorAction.REPORT)
                .onUnmappableCharacter(CodingErrorAction.REPORT);
        try {
            return decoder.decode(ByteBuffer.wrap(bytes)).toString();
        } catch (CharacterCodingException e) {
            throw new ModConfigException("config file is not valid UTF-8", e);
        }
    }

    private static boolean parseBoolean(String key, String raw) throws ModConfigException {
        String value = raw == null ? "" : raw.trim().toLowerCase(Locale.ROOT);
        if (value.equals("true")) {
            return true;
        }
        if (value.equals("false")) {
            return false;
        }
        throw new ModConfigException(key + " must be true or false");
    }

    private static MissingBinaryAction parseMissingBinary(String raw) throws ModConfigException {
        String value = raw == null ? "" : raw.trim().toLowerCase(Locale.ROOT);
        return switch (value) {
            case "ask" -> MissingBinaryAction.ASK;
            case "allow" -> MissingBinaryAction.ALLOW;
            case "deny" -> MissingBinaryAction.DENY;
            default -> throw new ModConfigException("missingBinary must be ask, allow, or deny");
        };
    }

    private static int parseListenPort(String raw) throws ModConfigException {
        String value = raw == null ? "" : raw.trim();
        if (value.isEmpty() || !value.matches("[0-9]+")) {
            throw new ModConfigException("headless.listenPort must be an integer from 1 to 65535");
        }
        int port;
        try {
            port = Integer.parseInt(value);
        } catch (NumberFormatException e) {
            throw new ModConfigException("headless.listenPort must be an integer from 1 to 65535", e);
        }
        if (port < 1 || port > 65535) {
            throw new ModConfigException("headless.listenPort must be an integer from 1 to 65535");
        }
        return port;
    }

    private static long parseLong(String key, String raw) throws ModConfigException {
        if (!raw.matches("-?[0-9]+")) {
            throw new ModConfigException(key + " must be an integer");
        }
        try {
            return Long.parseLong(raw);
        } catch (NumberFormatException e) {
            throw new ModConfigException(key + " is out of range", e);
        }
    }

    private static String serializeOverrides(Map<String, Object> values) {
        if (values.isEmpty()) {
            return "{}";
        }
        StringBuilder out = new StringBuilder("{");
        boolean first = true;
        for (Map.Entry<String, Object> entry : values.entrySet()) {
            if (!first) {
                out.append(',');
            }
            first = false;
            out.append('"').append(entry.getKey()).append("\":");
            Object value = entry.getValue();
            if (value instanceof Boolean || value instanceof Long) {
                out.append(value);
            } else {
                throw new IllegalStateException("unsupported override type");
            }
        }
        out.append('}');
        return out.toString();
    }

    public boolean enabled() {
        return enabled;
    }

    public MissingBinaryAction missingBinary() {
        return missingBinary;
    }

    public int listenPort() {
        return listenPort;
    }

    public boolean dnsFilterCheck() {
        return dnsFilterCheck;
    }

    public Map<String, Object> overrides() {
        return overrides;
    }

    public String overridesJson() {
        return overridesJson;
    }

    /** Arguments passed to the verified headless binary. */
    public List<String> commandLine(Path binary) {
        List<String> args = new ArrayList<>(6);
        args.add(binary.toString());
        args.add("--listen-port");
        args.add(Integer.toString(listenPort));
        args.add("--overrides");
        args.add(overridesJson);
        if (!dnsFilterCheck) {
            args.add("--dns-filter-check=false");
        }
        args.add("--watch-stdin");
        return List.copyOf(args);
    }
}
