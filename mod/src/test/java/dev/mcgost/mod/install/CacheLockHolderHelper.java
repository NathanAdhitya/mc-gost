package dev.mcgost.mod.install;

import java.io.IOException;
import java.nio.channels.FileChannel;
import java.nio.channels.FileLock;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.StandardOpenOption;

/**
 * Test-only helper process that holds the mod cache file lock until the parent
 * sends the release command on stdin or closes stdin.
 */
public final class CacheLockHolderHelper {
    static final String LOCKED_MARKER = "LOCKED";
    static final String RELEASED_MARKER = "RELEASED";
    static final String RELEASE_COMMAND = "release";

    private CacheLockHolderHelper() {}

    public static void main(String[] args) throws Exception {
        if (args.length != 1) {
            System.err.println("usage: CacheLockHolderHelper <lock-path>");
            System.exit(2);
            return;
        }
        Path lockPath = Path.of(args[0]);
        Path parent = lockPath.getParent();
        if (parent != null) {
            Files.createDirectories(parent);
        }
        try (FileChannel channel = FileChannel.open(
                        lockPath, StandardOpenOption.CREATE, StandardOpenOption.WRITE);
                FileLock lock = channel.lock()) {
            if (!lock.isValid()) {
                throw new IOException("failed to acquire cache lock");
            }
            System.out.println(LOCKED_MARKER);
            System.out.flush();
            waitForRelease();
            System.out.println(RELEASED_MARKER);
            System.out.flush();
        }
    }

    private static void waitForRelease() throws IOException {
        StringBuilder command = new StringBuilder();
        int value;
        while ((value = System.in.read()) != -1) {
            if (value == '\n' || value == '\r') {
                if (command.toString().equals(RELEASE_COMMAND)) {
                    return;
                }
                command.setLength(0);
            } else {
                command.append((char) value);
            }
        }
    }
}
