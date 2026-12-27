package dev.mcgost.mod.launch;

import dev.mcgost.mod.config.ModConfig;
import dev.mcgost.mod.install.BinaryInstaller;
import dev.mcgost.mod.release.BuildManifest;
import dev.mcgost.mod.release.TargetPlatform;
import java.io.IOException;
import java.nio.file.Path;
import java.util.concurrent.CountDownLatch;

/** Fakes each launch stage so failures can be injected one at a time. */
final class FakeLaunchDependencies implements LaunchController.Dependencies {
    ModConfig config;
    BuildManifest manifest;
    TargetPlatform platform;
    Path cacheDir = Path.of("/tmp/mc-gost-cache-test");
    Path binary = Path.of("/tmp/mc-gost-binary-test");
    BinaryInstaller.CacheInspection inspection =
            new BinaryInstaller.CacheInspection(binary, BinaryInstaller.CacheState.VALID);
    Process process;

    Throwable configFailure;
    Throwable manifestFailure;
    Throwable platformFailure;
    Throwable cacheFailure;
    Throwable inspectFailure;
    Throwable installFailure;
    Throwable noticeFailure;
    Throwable startFailure;
    Throwable hookFailure;

    int configCalls;
    int manifestCalls;
    int platformCalls;
    int cacheCalls;
    int inspectCalls;
    int installCalls;
    int noticeCalls;
    int startCalls;
    int hookCalls;

    Runnable capturedHook;
    Path loadedConfigDir;
    Path installedCacheDir;
    MissingBinaryNotice capturedNotice;
    ModConfig startedConfig;
    Path startedBinary;

    CountDownLatch inspectEntered = new CountDownLatch(0);
    CountDownLatch inspectRelease = new CountDownLatch(0);
    CountDownLatch inspectInterrupted = new CountDownLatch(1);
    CountDownLatch installEntered = new CountDownLatch(0);
    CountDownLatch installRelease = new CountDownLatch(0);
    CountDownLatch installInterrupted = new CountDownLatch(1);
    CountDownLatch noticeEntered = new CountDownLatch(0);
    CountDownLatch noticeRelease = new CountDownLatch(0);
    CountDownLatch noticeInterrupted = new CountDownLatch(1);

    FakeLaunchDependencies() throws IOException {
        config = ModConfig.parse("missingBinary=allow\n");
        manifest = BuildManifest.loadDefault();
        platform = new TargetPlatform("linux", "amd64");
    }

    private static void throwIfSet(Throwable failure) throws Exception {
        if (failure == null) {
            return;
        }
        if (failure instanceof Error error) {
            throw error;
        }
        if (failure instanceof Exception exception) {
            throw exception;
        }
        throw new RuntimeException(failure);
    }

    @Override
    public ModConfig loadConfig(Path configDir) throws Exception {
        configCalls++;
        loadedConfigDir = configDir;
        throwIfSet(configFailure);
        return config;
    }

    @Override
    public BuildManifest loadManifest() throws Exception {
        manifestCalls++;
        throwIfSet(manifestFailure);
        return manifest;
    }

    @Override
    public TargetPlatform detectPlatform() throws Exception {
        platformCalls++;
        throwIfSet(platformFailure);
        return platform;
    }

    @Override
    public Path cacheDir() throws Exception {
        cacheCalls++;
        throwIfSet(cacheFailure);
        return cacheDir;
    }

    @Override
    public BinaryInstaller.CacheInspection inspectBinary(
            BuildManifest manifest, TargetPlatform platform, Path cacheDir) throws Exception {
        inspectCalls++;
        installedCacheDir = cacheDir;
        inspectEntered.countDown();
        try {
            inspectRelease.await();
        } catch (InterruptedException e) {
            inspectInterrupted.countDown();
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while waiting in fake inspector", e);
        }
        throwIfSet(inspectFailure);
        return inspection;
    }

    @Override
    public Path installBinary(BuildManifest manifest, TargetPlatform platform, Path cacheDir)
            throws Exception {
        installCalls++;
        installedCacheDir = cacheDir;
        installEntered.countDown();
        try {
            installRelease.await();
        } catch (InterruptedException e) {
            installInterrupted.countDown();
            Thread.currentThread().interrupt();
            throw new IOException("interrupted while waiting in fake installer", e);
        }
        throwIfSet(installFailure);
        return binary;
    }

    @Override
    public void logMissingBinaryNotice(MissingBinaryNotice notice) throws Exception {
        noticeCalls++;
        capturedNotice = notice;
        noticeEntered.countDown();
        try {
            noticeRelease.await();
        } catch (InterruptedException e) {
            noticeInterrupted.countDown();
            Thread.currentThread().interrupt();
            throw e;
        }
        throwIfSet(noticeFailure);
    }

    @Override
    public Process startChild(Path binary, ModConfig config) throws Exception {
        startCalls++;
        startedBinary = binary;
        startedConfig = config;
        throwIfSet(startFailure);
        if (process == null) {
            process = new FakeProcess(new byte[0], 0, true, true);
        }
        return process;
    }

    @Override
    public void registerShutdownHook(Runnable hook) throws Exception {
        hookCalls++;
        throwIfSet(hookFailure);
        capturedHook = hook;
    }
}
