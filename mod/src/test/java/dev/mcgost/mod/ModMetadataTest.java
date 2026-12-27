package dev.mcgost.mod;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.regex.Matcher;
import java.util.regex.Pattern;
import org.junit.jupiter.api.Test;

class ModMetadataTest {
    @Test
    void fabricMetadataTargetsClientAndRequiresMinecraft1205() throws Exception {
        String json = readResource("/fabric.mod.json");

        assertTrue(Pattern.compile("\"id\"\\s*:\\s*\"mcgost\"").matcher(json).find());
        assertTrue(Pattern.compile("\"environment\"\\s*:\\s*\"client\"").matcher(json).find());
        assertTrue(json.contains("dev.mcgost.mod.fabric.McGostFabricEntrypoint"));
        assertFalse(literalJsonValue(json, "minecraft").equals("*"));
        assertEquals(">=1.20.5", literalJsonValue(json, "minecraft"));
        assertEquals(">=21", literalJsonValue(json, "java"));
        assertFalse(json.contains("${version}"), "version placeholder must be expanded");
    }

    @Test
    void neoforgeMetadataTargetsClientAndRequiresMinecraft1205() throws Exception {
        String toml = readResource("/META-INF/neoforge.mods.toml");

        Map<String, String> root = parseAssignments(toml.split("\\[\\[")[0]);
        assertEquals("javafml", root.get("modLoader"));
        assertTrue(toml.contains("modId = \"mcgost\""));
        assertFalse(toml.contains("${version}"), "version placeholder must be expanded");

        List<Map<String, String>> dependencies = dependencyBlocks(toml);
        assertTrue(dependencies.size() >= 2);
        boolean hasMinecraft = false;
        boolean hasNeoForge = false;
        for (Map<String, String> dependency : dependencies) {
            assertEquals("CLIENT", dependency.get("side"));
            String modId = dependency.get("modId");
            if ("minecraft".equals(modId)) {
                hasMinecraft = true;
                String range = dependency.get("versionRange");
                assertNotNull(range);
                assertFalse(range.contains("*"));
                assertTrue(range.startsWith("[1.20.5,"), "unexpected Minecraft range: " + range);
            }
            if ("neoforge".equals(modId)) {
                hasNeoForge = true;
            }
        }
        assertTrue(hasMinecraft);
        assertTrue(hasNeoForge);
    }

    private static String readResource(String name) throws Exception {
        try (InputStream in = ModMetadataTest.class.getResourceAsStream(name)) {
            assertNotNull(in, "missing resource " + name);
            return new String(in.readAllBytes(), StandardCharsets.UTF_8);
        }
    }

    private static String literalJsonValue(String json, String key) {
        Matcher matcher = Pattern.compile("\"" + Pattern.quote(key) + "\"\\s*:\\s*\"([^\"]*)\"").matcher(json);
        assertTrue(matcher.find(), "missing JSON key " + key);
        return matcher.group(1);
    }

    private static List<Map<String, String>> dependencyBlocks(String toml) {
        List<Map<String, String>> blocks = new ArrayList<>();
        String[] sections = toml.split("(?m)^\\[\\[dependencies\\.mcgost\\]\\]\\s*$");
        for (int i = 1; i < sections.length; i++) {
            String section = sections[i].split("\\[\\[", 2)[0];
            blocks.add(parseAssignments(section));
        }
        return blocks;
    }

    private static Map<String, String> parseAssignments(String text) {
        Map<String, String> values = new LinkedHashMap<>();
        Matcher matcher = Pattern.compile("(?m)^\\s*([A-Za-z0-9_]+)\\s*=\\s*\"([^\"]*)\"\\s*$").matcher(text);
        while (matcher.find()) {
            values.put(matcher.group(1), matcher.group(2));
        }
        return values;
    }
}
