using System.Diagnostics;
using System.Text;
using Microsoft.Win32;

namespace Qalum.Desktop.Services;

public sealed class PlatformServices : IDesktopPlatform
{
    private const string RunKey = @"Software\Microsoft\Windows\CurrentVersion\Run";
    private readonly string _executablePath;

    public PlatformServices(string? executablePath = null)
    {
        _executablePath = Path.GetFullPath(executablePath
            ?? Environment.ProcessPath
            ?? throw new InvalidOperationException("Cannot locate the desktop executable."));
    }

    public static bool IsSafeBrowserUrl(string? url) =>
        !string.IsNullOrWhiteSpace(url) && !url.Any(char.IsControl)
        && Uri.TryCreate(url, UriKind.Absolute, out var uri)
        && uri.IsWellFormedOriginalString()
        && (uri.Scheme == Uri.UriSchemeHttp || uri.Scheme == Uri.UriSchemeHttps)
        && !string.IsNullOrEmpty(uri.Host);

    public void OpenBrowser(string url)
    {
        if (!IsSafeBrowserUrl(url)) throw new ArgumentException("Only absolute HTTP and HTTPS browser URLs are supported.", nameof(url));
        using var process = Process.Start(new ProcessStartInfo(url) { UseShellExecute = true });
    }

    /// <summary>A path Desktop will hand to the file manager: absolute, without control characters, and an existing file.</summary>
    public static bool IsRevealablePath(string? path) =>
        !string.IsNullOrWhiteSpace(path) && !path.Any(char.IsControl) && !path.Contains('"')
        && Path.IsPathFullyQualified(path) && File.Exists(path);

    /// <summary>
    /// Shows a stack's compose file where it lies: Windows <c>explorer /select,"file"</c>, macOS <c>open -R file</c>, Linux
    /// the file manager on its directory (<c>xdg-open dir</c>; there is no common way to select a file). The file itself
    /// is never opened with its default program: only the directory, or the file manager selecting it.
    /// </summary>
    public void RevealInFileManager(string file)
    {
        if (!IsRevealablePath(file)) throw new ArgumentException("Only an existing file with an absolute path can be shown.", nameof(file));
        var full = Path.GetFullPath(file);
        ProcessStartInfo start;
        if (OperatingSystem.IsWindows())
        {
            // Explorer parses its own command line: "/select," and the quoted path are one argument.
            var explorer = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Windows), "explorer.exe");
            start = new ProcessStartInfo(explorer, "/select,\"" + full + "\"") { UseShellExecute = false };
        }
        else if (OperatingSystem.IsMacOS()) start = NewProcess("/usr/bin/open", "-R", full);
        else start = NewProcess("xdg-open", Path.GetDirectoryName(full) ?? full);
        using var process = Process.Start(start);
    }

    /// <summary>
    /// V7 <c>qalum desktop</c>: starts this executable again, without arguments, so the CLI that ran the
    /// plugin can return at once. The new process holds nothing of the terminal: on Windows the shell
    /// starts it without inheriting handles (and a GUI executable gets no console window); elsewhere its
    /// standard streams are pipes that are closed straight away. It keeps the environment
    /// (<c>QALUM_CONFIG_HOME</c>, <c>QALUM_DESKTOP_HOME</c>) and runs from its own directory, so it
    /// does not hold the terminal's working directory.
    /// </summary>
    public static void StartDetached(string executablePath)
    {
        var start = new ProcessStartInfo(executablePath) { WorkingDirectory = Path.GetDirectoryName(executablePath) ?? "" };
        if (OperatingSystem.IsWindows())
        {
            start.UseShellExecute = true;
            using var shell = Process.Start(start);
            return;
        }
        start.UseShellExecute = false;
        start.RedirectStandardInput = start.RedirectStandardOutput = start.RedirectStandardError = true;
        using var process = Process.Start(start) ?? throw new InvalidOperationException("Qalum Desktop did not start.");
        process.StandardInput.Close();
        process.StandardOutput.Close();
        process.StandardError.Close();
    }

    public bool GetAutoStart()
    {
        if (OperatingSystem.IsWindows())
        {
            using var key = Registry.CurrentUser.OpenSubKey(RunKey);
            return string.Equals(key?.GetValue(AutoStartRegistration.Name) as string,
                AutoStartRegistration.WindowsCommand(_executablePath), StringComparison.OrdinalIgnoreCase);
        }
        var path = AutoStartPath();
        return File.Exists(path) && File.ReadAllText(path) == RegistrationContent();
    }

    public void SetAutoStart(bool enabled)
    {
        if (OperatingSystem.IsWindows())
        {
            using var key = Registry.CurrentUser.CreateSubKey(RunKey);
            if (enabled) key.SetValue(AutoStartRegistration.Name, AutoStartRegistration.WindowsCommand(_executablePath));
            else key.DeleteValue(AutoStartRegistration.Name, throwOnMissingValue: false);
            return;
        }
        var path = AutoStartPath();
        if (!enabled)
        {
            if (File.Exists(path)) File.Delete(path);
            return;
        }
        Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        File.WriteAllText(path, RegistrationContent(), new UTF8Encoding(false));
    }

    private string RegistrationContent() => OperatingSystem.IsMacOS()
        ? AutoStartRegistration.MacLaunchAgent(_executablePath)
        : AutoStartRegistration.LinuxDesktopEntry(_executablePath);

    private static string AutoStartPath()
    {
        if (OperatingSystem.IsMacOS())
            return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), "Library", "LaunchAgents", AutoStartRegistration.MacLabel + ".plist");
        var config = Environment.GetEnvironmentVariable("XDG_CONFIG_HOME");
        if (string.IsNullOrWhiteSpace(config) || !Path.IsPathFullyQualified(config))
            config = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.UserProfile), ".config");
        return Path.Combine(config, "autostart", "qalum-desktop.desktop");
    }

    /// <summary>Notifications are best effort: unavailable desktop notification facilities never fail tunnel actions.</summary>
    public async Task NotifyAsync(string title, string body, CancellationToken ct = default)
    {
        ct.ThrowIfCancellationRequested();
        try
        {
            ProcessStartInfo start;
            if (OperatingSystem.IsWindows())
            {
                // User content is encoded as data, never interpolated into PowerShell syntax.
                var titleData = Convert.ToBase64String(Encoding.UTF8.GetBytes(title));
                var bodyData = Convert.ToBase64String(Encoding.UTF8.GetBytes(body));
                var script = "Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; "
                    + "$n = New-Object System.Windows.Forms.NotifyIcon; try { "
                    + "$n.Icon = [System.Drawing.SystemIcons]::Application; $n.Visible = $true; "
                    + $"$n.BalloonTipTitle = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('{titleData}')); "
                    + $"$n.BalloonTipText = [Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('{bodyData}')); "
                    + "$n.ShowBalloonTip(4000); Start-Sleep -Milliseconds 4500 } finally { $n.Dispose() }";
                var powershell = Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.System), "WindowsPowerShell", "v1.0", "powershell.exe");
                start = NewProcess(powershell, "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-EncodedCommand",
                    Convert.ToBase64String(Encoding.Unicode.GetBytes(script)));
            }
            else if (OperatingSystem.IsMacOS())
            {
                start = NewProcess("/usr/bin/osascript", "-e", "on run argv\ndisplay notification (item 2 of argv) with title (item 1 of argv)\nend run", title, body);
            }
            else
            {
                start = NewProcess("notify-send", "--app-name=Qalum", "--", title, body);
            }
            using var process = Process.Start(start);
            if (process is null) return;
            using var timeout = CancellationTokenSource.CreateLinkedTokenSource(ct);
            timeout.CancelAfter(TimeSpan.FromSeconds(12));
            try { await process.WaitForExitAsync(timeout.Token).ConfigureAwait(false); }
            catch (OperationCanceledException)
            {
                try { if (!process.HasExited) process.Kill(entireProcessTree: true); } catch (InvalidOperationException) { }
                ct.ThrowIfCancellationRequested();
            }
        }
        catch (System.ComponentModel.Win32Exception) { }
        catch (IOException) { }
        catch (InvalidOperationException) { }
    }

    /// <summary>
    /// DT-070: runs the daemon's boot entry, never the CLI. Windows: the Task Scheduler task, through its API (no
    /// console window). Linux: <c>systemctl --user start</c> of the user unit. macOS: the LaunchDaemon is in the system
    /// domain, which only root may start, so the answer is the command to run.
    /// </summary>
    public async Task<DaemonStartResult> StartDaemonAsync(string scope, CancellationToken ct = default)
    {
        if (OperatingSystem.IsWindows())
            return await Task.Run(() => OperatingSystem.IsWindows() ? RunWindowsTask(scope) : new(DaemonStartOutcome.Failed), ct).ConfigureAwait(false);
        if (OperatingSystem.IsMacOS()) return new(DaemonStartOutcome.NeedsAdministrator, DaemonAutostart.MacStartCommand(scope));
        var unit = DaemonAutostart.LinuxUnitPath(scope, Environment.GetEnvironmentVariable("XDG_CONFIG_HOME"),
            Environment.GetFolderPath(Environment.SpecialFolder.UserProfile));
        if (!File.Exists(unit)) return new(DaemonStartOutcome.NotRegistered);
        try
        {
            var start = NewProcess("systemctl", "--user", "start", DaemonAutostart.LinuxUnitName(scope));
            start.RedirectStandardError = true;
            using var process = Process.Start(start) ?? throw new InvalidOperationException("systemctl did not start.");
            var error = await process.StandardError.ReadToEndAsync(ct).ConfigureAwait(false);
            await process.WaitForExitAsync(ct).ConfigureAwait(false);
            return process.ExitCode == 0 ? new(DaemonStartOutcome.Requested) : new(DaemonStartOutcome.Failed, error.Trim());
        }
        catch (Exception ex) when (ex is System.ComponentModel.Win32Exception or InvalidOperationException or IOException)
        {
            return new(DaemonStartOutcome.Failed, ex.Message);
        }
    }

    [System.Runtime.Versioning.SupportedOSPlatform("windows")]
    private static DaemonStartResult RunWindowsTask(string scope)
    {
        const int FileNotFound = unchecked((int)0x80070002), PathNotFound = unchecked((int)0x80070003);
        var type = Type.GetTypeFromProgID("Schedule.Service");
        if (type is null) return new(DaemonStartOutcome.Failed, "Task Scheduler is not available.");
        dynamic service = Activator.CreateInstance(type)!;
        try
        {
            service.Connect();
            dynamic task;
            try { task = service.GetFolder(DaemonAutostart.WindowsTaskFolder).GetTask(DaemonAutostart.WindowsTaskName(scope)); }
            // A task an administrator registered may also be invisible to this account: the same answer.
            catch (System.Runtime.InteropServices.COMException ex) when (ex.HResult is FileNotFound or PathNotFound) { return new(DaemonStartOutcome.NotRegistered); }
            catch (FileNotFoundException) { return new(DaemonStartOutcome.NotRegistered); }
            catch (DirectoryNotFoundException) { return new(DaemonStartOutcome.NotRegistered); }
            if (!(bool)task.Enabled) return new(DaemonStartOutcome.Failed, "The task " + DaemonAutostart.WindowsTaskPath(scope) + " is disabled.");
            task.Run(null);
            return new(DaemonStartOutcome.Requested);
        }
        catch (UnauthorizedAccessException ex) { return new(DaemonStartOutcome.NotPermitted, ex.Message); }
        catch (System.Runtime.InteropServices.COMException ex) { return new(DaemonStartOutcome.Failed, ex.Message); }
        finally { System.Runtime.InteropServices.Marshal.FinalReleaseComObject(service); }
    }

    private static ProcessStartInfo NewProcess(string executable, params string[] arguments)
    {
        var start = new ProcessStartInfo(executable)
        {
            UseShellExecute = false,
            CreateNoWindow = true,
            WindowStyle = ProcessWindowStyle.Hidden
        };
        foreach (var argument in arguments) start.ArgumentList.Add(argument);
        return start;
    }
}
