namespace Qalum.Desktop.Services;

/// <summary>How a request to start the daemon through its boot entry ended.</summary>
public enum DaemonStartOutcome
{
    /// <summary>The operating system was asked to run the entry; the daemon is on its way (or already there).</summary>
    Requested,
    /// <summary>No boot entry for this configuration directory (or this account cannot see it).</summary>
    NotRegistered,
    /// <summary>The entry exists, but this account may not run it.</summary>
    NotPermitted,
    /// <summary>Only an administrator can start the entry (macOS: a LaunchDaemon in the system domain).</summary>
    NeedsAdministrator,
    /// <summary>The entry exists but is disabled, or the request failed; <see cref="DaemonStartResult.Detail"/> says why.</summary>
    Failed
}

/// <summary>The outcome and the operating system's own words, when it gave any.</summary>
public sealed record DaemonStartResult(DaemonStartOutcome Outcome, string Detail = "");

/// <summary>
/// DT-070: the daemon's boot entry, by the names <c>qalum daemon autostart enable</c> gives it
/// (<c>internal/cli/autostart/autostart.go</c>, checked by its <c>autostart_test.go</c>): Desktop asks the operating
/// system to run that entry and never runs the CLI itself. The scope is the configuration directory's
/// (<c>DaemonEndpoint.Scope</c>, the same as the daemon's pipe name).
/// </summary>
public static class DaemonAutostart
{
    /// <summary>Windows: the Task Scheduler folder and the task in it.</summary>
    public const string WindowsTaskFolder = @"\qalum";
    public static string WindowsTaskName(string scope) => "daemon-" + scope;
    public static string WindowsTaskPath(string scope) => WindowsTaskFolder + @"\" + WindowsTaskName(scope);

    /// <summary>Linux: the systemd user unit and where it lives.</summary>
    public static string LinuxUnitName(string scope) => "qalum-daemon-" + scope + ".service";
    public static string LinuxUnitPath(string scope, string? xdgConfigHome, string home) =>
        Path.Combine(string.IsNullOrEmpty(xdgConfigHome) ? Path.Combine(home, ".config") : xdgConfigHome, "systemd", "user", LinuxUnitName(scope));

    /// <summary>macOS: the LaunchDaemon's label (in the system domain, so starting it is root's).</summary>
    public static string MacLabel(string scope) => "net.qalum.daemon." + scope;
    public static string MacStartCommand(string scope) => "sudo launchctl kickstart system/" + MacLabel(scope);
}
