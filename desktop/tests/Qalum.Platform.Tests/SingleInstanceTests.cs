using System.IO.Pipes;
using System.Security.AccessControl;
using System.Security.Principal;
using Qalum.Desktop.Services;

namespace Qalum.Platform.Tests;

/// <summary>V10: the single-instance lock, channel names and the start decision. Nothing here waits on a clock.</summary>
public sealed class SingleInstanceTests
{
    [Fact]
    public void ThePipeNameComesFromTheDirectoryAndIgnoresCaseAndATrailingSeparator()
    {
        if (!OperatingSystem.IsWindows()) return;
        var name = SingleInstance.ChannelAddress(@"C:\Users\me\AppData\Local\Qalum\Desktop", windows: true);
        Assert.Matches("^qalum-desktop-[0-9a-f]{8}$", name);
        Assert.Equal(name, SingleInstance.ChannelAddress(@"c:\users\ME\AppData\Local\Qalum\Desktop\", windows: true));
        Assert.NotEqual(name, SingleInstance.ChannelAddress(@"C:\Users\other\AppData\Local\Qalum\Desktop", windows: true));
        Assert.NotEqual(name, SingleInstance.ChannelAddress(@"D:\scratch\desktop-home", windows: true));
    }

    [Fact]
    public void TheSocketLivesInThePreferencesDirectory()
    {
        var directory = Path.Combine(Path.GetTempPath(), "qalum-si-name");
        Assert.Equal(Path.Combine(directory, SingleInstance.SocketFileName), SingleInstance.ChannelAddress(directory + Path.DirectorySeparatorChar, windows: false));
    }

    [Theory]
    [InlineData("show", true)]
    [InlineData("SHOW", false)]
    [InlineData("show ", false)]
    [InlineData("", false)]
    [InlineData(null, false)]
    [InlineData("quit", false)]
    public void OnlyTheShowLineIsARequest(string? line, bool show) => Assert.Equal(show, SingleInstance.IsShowRequest(line));

    [Fact]
    public async Task TheFirstStartTakesTheLockAndAsksNothing()
    {
        var calls = new List<string>();
        var (outcome, instance) = await SingleInstance.ClaimAsync(() => { calls.Add("lock"); return "held"; },
            () => { calls.Add("show"); return Task.FromResult(true); }, () => { calls.Add("pause"); return Task.CompletedTask; }, minimized: false, attempts: 3);
        Assert.Equal(ClaimOutcome.First, outcome);
        Assert.Equal("held", instance);
        Assert.Equal(["lock"], calls);
    }

    [Fact]
    public async Task ALaterStartAsksTheRunningDesktopOnce()
    {
        var calls = new List<string>();
        var (outcome, instance) = await SingleInstance.ClaimAsync<string>(() => { calls.Add("lock"); return null; },
            () => { calls.Add("show"); return Task.FromResult(true); }, () => { calls.Add("pause"); return Task.CompletedTask; }, minimized: false, attempts: 3);
        Assert.Equal(ClaimOutcome.Shown, outcome);
        Assert.Null(instance);
        Assert.Equal(["lock", "show"], calls);
    }

    [Fact]
    public async Task AMinimizedLaterStartLeavesTheRunningDesktopAlone()
    {
        var calls = new List<string>();
        var (outcome, _) = await SingleInstance.ClaimAsync<string>(() => { calls.Add("lock"); return null; },
            () => { calls.Add("show"); return Task.FromResult(true); }, () => { calls.Add("pause"); return Task.CompletedTask; }, minimized: true, attempts: 3);
        Assert.Equal(ClaimOutcome.AlreadyRunning, outcome);
        Assert.Equal(["lock"], calls);
    }

    [Fact]
    public async Task AnUnansweredLockIsRetriedThenGivenUpWithoutAWindow()
    {
        var calls = new List<string>();
        var (outcome, instance) = await SingleInstance.ClaimAsync<string>(() => { calls.Add("lock"); return null; },
            () => { calls.Add("show"); return Task.FromResult(false); }, () => { calls.Add("pause"); return Task.CompletedTask; }, minimized: false, attempts: 3);
        Assert.Equal(ClaimOutcome.NoAnswer, outcome);
        Assert.Null(instance);
        Assert.Equal(["lock", "show", "pause", "lock", "show", "pause", "lock", "show"], calls);
    }

    [Fact]
    public async Task ADesktopThatEndsWhileALaterStartRetriesHandsOverTheLock()
    {
        var tries = 0;
        var (outcome, instance) = await SingleInstance.ClaimAsync(() => ++tries == 2 ? "taken" : null,
            () => Task.FromResult(false), () => Task.CompletedTask, minimized: false, attempts: 5);
        Assert.Equal(ClaimOutcome.First, outcome);
        Assert.Equal("taken", instance);
    }

    [Fact]
    public void TheLockIsHeldUntilDisposedAndALeftoverFileDoesNotCount()
    {
        WithDirectories((home, other) =>
        {
            Directory.CreateDirectory(home);
            File.WriteAllText(Path.Combine(home, SingleInstance.LockFileName), "left by a Desktop that crashed");
            using (var first = SingleInstance.TryAcquire(home))
            {
                Assert.NotNull(first);
                Assert.Null(SingleInstance.TryAcquire(home));
                // Another preferences directory is another Desktop.
                using var elsewhere = SingleInstance.TryAcquire(other);
                Assert.NotNull(elsewhere);
            }
            using var again = SingleInstance.TryAcquire(home);
            Assert.NotNull(again);
            Assert.True(File.Exists(Path.Combine(home, SingleInstance.LockFileName)));
        });
    }

    [Fact]
    public void OnlyTheOwnerCanReadOrWriteTheLockAndTheSocket()
    {
        WithDirectories((home, _) =>
        {
            if (OperatingSystem.IsWindows()) return;
            using var instance = SingleInstance.TryAcquire(home)!;
            instance.Listen();
            Assert.Null(instance.ChannelProblem);
            Assert.Equal(UnixFileMode.UserRead | UnixFileMode.UserWrite, File.GetUnixFileMode(Path.Combine(home, SingleInstance.LockFileName)));
            Assert.Equal(UnixFileMode.UserRead | UnixFileMode.UserWrite, File.GetUnixFileMode(instance.Channel));
            Assert.Equal(UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute, File.GetUnixFileMode(home));
            instance.Dispose();
            Assert.False(File.Exists(instance.Channel));
        });
    }

    [Fact]
    public void ThePipeGrantsTheCurrentUserAlone()
    {
        if (!OperatingSystem.IsWindows()) return;
        using var server = SingleInstance.CreatePipeServer(SingleInstance.PipePrefix + "test-" + Guid.NewGuid().ToString("N"));
        var rules = server.GetAccessControl().GetAccessRules(true, true, typeof(SecurityIdentifier)).Cast<PipeAccessRule>().ToList();
        using var me = WindowsIdentity.GetCurrent();
        var rule = Assert.Single(rules);
        Assert.Equal(AccessControlType.Allow, rule.AccessControlType);
        Assert.Equal(me.Owner, rule.IdentityReference);
    }

    [Fact]
    public async Task ShowReachesTheHolderAndARequestBeforeTheWindowExistsIsKept()
    {
        await WithDirectoriesAsync(async (home, other) =>
        {
            using var instance = SingleInstance.TryAcquire(home)!;
            instance.Listen();
            Assert.Null(instance.ChannelProblem);
            // No window yet: the request is answered and remembered.
            Assert.True(await SingleInstance.RequestShowAsync(home, TimeSpan.FromSeconds(5)));
            var shown = 0;
            instance.OnShow(() => Interlocked.Increment(ref shown));
            Assert.Equal(1, shown);
            Assert.True(await SingleInstance.RequestShowAsync(home, TimeSpan.FromSeconds(5)));
            Assert.Equal(2, shown);
            // Nobody listens for another directory; a zero timeout tries once without waiting.
            Assert.False(await SingleInstance.RequestShowAsync(other, TimeSpan.Zero));
            // Ending Desktop stops answering before the lock goes.
            instance.StopListening();
            Assert.False(await SingleInstance.RequestShowAsync(home, TimeSpan.Zero));
            Assert.Equal(2, shown);
        });
    }

    private static void WithDirectories(Action<string, string> test) =>
        WithDirectoriesAsync((a, b) => { test(a, b); return Task.CompletedTask; }).GetAwaiter().GetResult();

    private static async Task WithDirectoriesAsync(Func<string, string, Task> test)
    {
        var root = Path.Combine(Path.GetTempPath(), "qalum-si-" + Guid.NewGuid().ToString("N")[..8]);
        try { await test(Path.Combine(root, "home"), Path.Combine(root, "other")); }
        finally { if (Directory.Exists(root)) Directory.Delete(root, recursive: true); }
    }
}
