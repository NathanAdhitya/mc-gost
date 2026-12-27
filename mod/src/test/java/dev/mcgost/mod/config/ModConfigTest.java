package dev.mcgost.mod.config;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

class ModConfigTest {
    @TempDir
    Path tempDir;

    @Test
    void autoCreatesDefaultConfig() throws Exception {
        Path configDir = tempDir.resolve("config");
        ModConfig config = ModConfig.loadOrCreate(configDir);

        assertTrue(config.enabled());
        assertEquals(MissingBinaryAction.ASK, config.missingBinary());
        assertEquals(25565, config.listenPort());
        assertTrue(config.dnsFilterCheck());
        assertEquals("{}", config.overridesJson());
        assertTrue(config.overrides().isEmpty());

        Path file = configDir.resolve(ModConfig.FILE_NAME);
        assertTrue(Files.isRegularFile(file));
        assertEquals(ModConfig.DEFAULT_CONTENT, Files.readString(file, StandardCharsets.UTF_8));
        assertTrue(ModConfig.DEFAULT_CONTENT.contains("missingBinary=ask\n"));
        assertTrue(ModConfig.DEFAULT_CONTENT.contains(
                "headless.listenPort=" + ModConfig.DEFAULT_LISTEN_PORT + "\n"));
        assertTrue(ModConfig.DEFAULT_CONTENT.contains("headless.dnsFilterCheck=true\n"));
    }

    @Test
    void writesThenReadsExplicitValuesAndPreservesZeroAndFalse() throws Exception {
        String text = String.join(
                "\n",
                "enabled=false",
                "missingBinary=deny",
                "headless.listenPort=25570",
                "headless.dnsFilterCheck=false",
                "headless.mtu=1400",
                "headless.sndwnd=0",
                "headless.rcvwnd=1",
                "headless.nodelay=0",
                "headless.interval=10",
                "headless.resend=0",
                "headless.nc=0",
                "headless.acknodelay=false",
                "headless.dscp=0",
                "");

        ModConfig config = ModConfig.parse(text);
        assertFalse(config.enabled());
        assertEquals(MissingBinaryAction.DENY, config.missingBinary());
        assertEquals(25570, config.listenPort());
        assertFalse(config.dnsFilterCheck());
        assertEquals(
                "{\"mtu\":1400,\"sndwnd\":0,\"rcvwnd\":1,\"nodelay\":0,\"interval\":10,"
                        + "\"resend\":0,\"nc\":0,\"acknodelay\":false,\"dscp\":0}",
                config.overridesJson());

        Path configDir = tempDir.resolve("config");
        Files.createDirectories(configDir);
        Files.writeString(configDir.resolve(ModConfig.FILE_NAME), text, StandardCharsets.UTF_8);
        ModConfig loaded = ModConfig.loadOrCreate(configDir);
        assertEquals(config.overridesJson(), loaded.overridesJson());
        assertFalse(loaded.enabled());
        assertEquals(MissingBinaryAction.DENY, loaded.missingBinary());
        assertEquals(25570, loaded.listenPort());
        assertFalse(loaded.dnsFilterCheck());
    }

    @Test
    void blankValuesAreOmittedAndAbsentKeysUseDefaults() throws Exception {
        String text = String.join(
                "\n",
                "headless.dnsFilterCheck=",
                "headless.mtu=",
                "headless.sndwnd=   ",
                "headless.rcvwnd=",
                "headless.nodelay=",
                "headless.interval=",
                "headless.resend=",
                "headless.nc=",
                "headless.acknodelay= ",
                "headless.dscp=",
                "");

        ModConfig config = ModConfig.parse(text);
        assertTrue(config.enabled());
        assertEquals(MissingBinaryAction.ASK, config.missingBinary());
        assertEquals(25565, config.listenPort());
        assertTrue(config.dnsFilterCheck());
        assertEquals("{}", config.overridesJson());
        assertTrue(config.overrides().isEmpty());
    }

    @Test
    void missingBinaryModesAreParsedAndInvalidValuesFailClosed() throws Exception {
        assertEquals(MissingBinaryAction.ASK, ModConfig.parse("missingBinary=ask\n").missingBinary());
        assertEquals(MissingBinaryAction.ALLOW, ModConfig.parse("missingBinary=allow\n").missingBinary());
        assertEquals(MissingBinaryAction.DENY, ModConfig.parse("missingBinary=deny\n").missingBinary());
        assertEquals(MissingBinaryAction.ALLOW, ModConfig.parse("missingBinary= ALLOW \n").missingBinary());

        for (String value : new String[] {"", "yes", "true", "1", "always", "ask allow"}) {
            ModConfigException error = assertThrows(
                    ModConfigException.class,
                    () -> ModConfig.parse("missingBinary=" + value + "\n"),
                    "missingBinary value should fail: " + value);
            assertTrue(error.getMessage().contains("missingBinary"));
        }
    }

    @Test
    void outOfRangeTuningValuesArePassedThroughForGoClamping() throws Exception {
        ModConfig config = ModConfig.parse("headless.mtu=99999\nheadless.sndwnd=-5\nheadless.acknodelay=true\n");
        assertEquals("{\"mtu\":99999,\"sndwnd\":-5,\"acknodelay\":true}", config.overridesJson());
    }

    @Test
    void invalidListenPortsFailClosed() {
        for (String value : new String[] {"", "0", "65536", "-1", "abc", "25565x", "1.5", "99999999999999999999"}) {
            ModConfigException error = assertThrows(
                    ModConfigException.class,
                    () -> ModConfig.parse("headless.listenPort=" + value + "\n"),
                    "port value should fail: " + value);
            assertTrue(error.getMessage().contains("headless.listenPort"));
        }
    }

    @Test
    void validListenPortBoundariesAreAccepted() throws Exception {
        assertEquals(1, ModConfig.parse("headless.listenPort=1\n").listenPort());
        assertEquals(65535, ModConfig.parse("headless.listenPort=65535\n").listenPort());
        assertEquals(25565, ModConfig.parse("enabled=TRUE\n").listenPort());
        assertTrue(ModConfig.parse("enabled=True\n").enabled());
        assertFalse(ModConfig.parse("enabled=FALSE\n").enabled());
    }

    @Test
    void invalidBooleansFailClosed() {
        assertThrows(ModConfigException.class, () -> ModConfig.parse("enabled=yes\n"));
        assertThrows(ModConfigException.class, () -> ModConfig.parse("headless.acknodelay=1\n"));
        assertThrows(ModConfigException.class, () -> ModConfig.parse("headless.acknodelay=maybe\n"));
        assertThrows(ModConfigException.class, () -> ModConfig.parse("headless.dnsFilterCheck=maybe\n"));
    }

    @Test
    void invalidIntegersFailClosed() {
        for (String value : new String[] {"abc", "1.5", "0x10", "--1", "999999999999999999999999"}) {
            ModConfigException error = assertThrows(
                    ModConfigException.class,
                    () -> ModConfig.parse("headless.mtu=" + value + "\n"),
                    "value should fail: " + value);
            assertTrue(error.getMessage().contains("headless.mtu"));
        }
    }

    @Test
    void unknownKeysFailClosed() {
        ModConfigException error = assertThrows(
                ModConfigException.class, () -> ModConfig.parse("variant=desktop\n"));
        assertTrue(error.getMessage().contains("unknown config key"));
        assertThrows(ModConfigException.class, () -> ModConfig.parse("garbage\n"));
    }

    @Test
    void rejectsDuplicateKeysAndAcceptsUtf8Bom() throws Exception {
        ModConfigException duplicate =
                assertThrows(ModConfigException.class, () -> ModConfig.parse("enabled=true\nenabled=false\n"));
        assertTrue(duplicate.getMessage().contains("duplicate"));

        ModConfig config = ModConfig.parse("\uFEFFenabled=false\nheadless.mtu=1350\n");
        assertFalse(config.enabled());
        assertEquals("{\"mtu\":1350}", config.overridesJson());
    }

    @Test
    void malformedPropertiesSyntaxFailsClosed() {
        ModConfigException error = assertThrows(
                ModConfigException.class, () -> ModConfig.parse("headless.mtu=\\uZZZZ\n"));
        assertTrue(error.getMessage().contains("properties syntax"));
    }

    @Test
    void oversizedConfigIsBoundedBeforeParsing() throws Exception {
        String text = "enabled=true\n" + "#".repeat(ModConfig.MAX_FILE_BYTES);
        ModConfigException error = assertThrows(ModConfigException.class, () -> ModConfig.parse(text));
        assertTrue(error.getMessage().contains("exceeds"));

        Path configDir = tempDir.resolve("big");
        Files.createDirectories(configDir);
        Files.writeString(configDir.resolve(ModConfig.FILE_NAME), text, StandardCharsets.UTF_8);
        assertThrows(ModConfigException.class, () -> ModConfig.loadOrCreate(configDir));
    }

    @Test
    void invalidUtf8AndDirectoryPathsFailClosed() throws Exception {
        Path configDir = tempDir.resolve("invalid-utf8");
        Files.createDirectories(configDir);
        Files.write(
                configDir.resolve(ModConfig.FILE_NAME),
                new byte[] {'e', 'n', 'a', 'b', 'l', 'e', 'd', '=', (byte) 0xFF, '\n'});
        ModConfigException error =
                assertThrows(ModConfigException.class, () -> ModConfig.loadOrCreate(configDir));
        assertTrue(error.getMessage().contains("UTF-8"));

        Path directoryConfig = tempDir.resolve("directory-config");
        Files.createDirectories(directoryConfig.resolve(ModConfig.FILE_NAME));
        assertThrows(ModConfigException.class, () -> ModConfig.loadOrCreate(directoryConfig));
    }

    @Test
    void buildsHeadlessCommandLineOnly() throws Exception {
        ModConfig config = ModConfig.parse(
                "headless.listenPort=25570\nheadless.mtu=1350\nheadless.acknodelay=false\n");
        Path binary = Path.of("/cache/mc-gost-headless");
        List<String> command = config.commandLine(binary);

        assertEquals(
                List.of(
                        binary.toString(),
                        "--listen-port",
                        "25570",
                        "--overrides",
                        "{\"mtu\":1350,\"acknodelay\":false}",
                        "--watch-stdin"),
                command);
        assertNotNull(config.overrides().get("mtu"));
        assertEquals(1350L, config.overrides().get("mtu"));

        ModConfig noDNS = ModConfig.parse("headless.dnsFilterCheck=false\n");
        assertEquals(
                List.of(
                        binary.toString(),
                        "--listen-port",
                        "25565",
                        "--overrides",
                        "{}",
                        "--dns-filter-check=false",
                        "--watch-stdin"),
                noDNS.commandLine(binary));
    }
}
