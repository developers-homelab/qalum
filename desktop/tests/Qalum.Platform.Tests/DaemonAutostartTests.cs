using Qalum.Desktop.Services;

namespace Qalum.Platform.Tests;

/// <summary>
/// DT-070: Desktop finds the daemon's boot entry by the names `qalum daemon autostart enable` gives it. The
/// expected values are the ones internal/cli/autostart/autostart_test.go pins for the same scope, so a rename on
/// either side fails one of the two.
/// </summary>
public sealed class DaemonAutostartTests
{
    private const string Scope = "1b49f8aa";

    [Fact]
    public void TheNamesAreTheCliAutostartNames()
    {
        Assert.Equal(@"\qalum\daemon-1b49f8aa", DaemonAutostart.WindowsTaskPath(Scope));
        Assert.Equal(@"\qalum", DaemonAutostart.WindowsTaskFolder);
        Assert.Equal("daemon-1b49f8aa", DaemonAutostart.WindowsTaskName(Scope));
        Assert.Equal("qalum-daemon-1b49f8aa.service", DaemonAutostart.LinuxUnitName(Scope));
        Assert.Equal("net.qalum.daemon.1b49f8aa", DaemonAutostart.MacLabel(Scope));
        Assert.Equal("sudo launchctl kickstart system/net.qalum.daemon.1b49f8aa", DaemonAutostart.MacStartCommand(Scope));
    }

    [Fact]
    public void TheLinuxUnitLivesInTheUsersSystemdDirectory()
    {
        Assert.Equal(Path.Combine("/xdg", "systemd", "user", "qalum-daemon-1b49f8aa.service"), DaemonAutostart.LinuxUnitPath(Scope, "/xdg", "/home/me"));
        Assert.Equal(Path.Combine("/home/me", ".config", "systemd", "user", "qalum-daemon-1b49f8aa.service"), DaemonAutostart.LinuxUnitPath(Scope, null, "/home/me"));
        Assert.Equal(Path.Combine("/home/me", ".config", "systemd", "user", "qalum-daemon-1b49f8aa.service"), DaemonAutostart.LinuxUnitPath(Scope, "", "/home/me"));
    }

    /// <summary>Read-only: on a machine with no entry for a made-up scope, the request says so and starts nothing.</summary>
    [Fact]
    public async Task AScopeWithNoBootEntryIsNotRegistered()
    {
        if (OperatingSystem.IsMacOS()) return;
        var result = await new PlatformServices(Path.Combine(AppContext.BaseDirectory, "unused")).StartDaemonAsync("00000000");
        Assert.Equal(DaemonStartOutcome.NotRegistered, result.Outcome);
    }
}
