using System.ComponentModel;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text;
using Avalonia;
using Qalum.Desktop.Services;

namespace Qalum.Desktop;

public static class Program
{
    [STAThread]
    public static int Main(string[] args)
    {
        var launch = PluginCommandLine.Parse(args, Version);
        switch (launch.Action)
        {
            case LaunchAction.OpenWindow:
                return OpenWindow(args);
            case LaunchAction.Detach:
                try
                {
                    PlatformServices.StartDetached(Environment.ProcessPath ?? throw new InvalidOperationException("Cannot locate the desktop executable."));
                    return 0;
                }
                catch (Exception ex) when (ex is Win32Exception or InvalidOperationException or IOException)
                {
                    Write(true, $"✗ could not open Qalum Desktop: {ex.Message}");
                    return 1;
                }
            default:
                Write(launch.ExitCode != 0, launch.Output);
                return launch.ExitCode;
        }
    }

    /// <summary>The single-instance lock and channel this Desktop holds (V10); null in tests and when the lock could not be taken.</summary>
    internal static SingleInstance? Instance { get; private set; }

    /// <summary>How many times a later start asks the running Desktop, and how long it waits in between (about 5 seconds in all).</summary>
    private const int ShowAttempts = 10;
    private static readonly TimeSpan ShowRetryDelay = TimeSpan.FromMilliseconds(250);
    private static readonly TimeSpan ShowConnectTimeout = TimeSpan.FromMilliseconds(250);

    /// <summary>
    /// V10: one Desktop per preferences directory, decided before Avalonia starts. A later start asks the
    /// running one to show its window and exits 0 without creating one; a <c>--minimized</c> start (login
    /// autostart) leaves it as it is. If the lock itself cannot be taken (the directory cannot be written),
    /// Desktop opens anyway and says why: the window matters more than the guarantee.
    /// </summary>
    private static int OpenWindow(string[] args)
    {
        var directory = SettingsStore.DefaultDirectory();
        SingleInstance? instance = null;
        try
        {
            var (outcome, claimed) = SingleInstance.ClaimAsync(
                () => SingleInstance.TryAcquire(directory),
                () => SingleInstance.RequestShowAsync(directory, ShowConnectTimeout),
                () => Task.Delay(ShowRetryDelay),
                minimized: args.Contains("--minimized"), attempts: ShowAttempts).GetAwaiter().GetResult();
            switch (outcome)
            {
                case ClaimOutcome.Shown:
                case ClaimOutcome.AlreadyRunning:
                    return 0;
                case ClaimOutcome.NoAnswer:
                    Write(true, $"Qalum Desktop is already running for {directory} but did not answer; no second window was opened. If no window appears, quit Qalum Desktop from its tray icon and start it again.");
                    return 0;
            }
            instance = claimed;
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or ArgumentException or NotSupportedException)
        {
            Write(true, $"! Qalum Desktop could not take its single-instance lock in {directory}: {ex.Message}. Opening without it.");
        }
        using (instance)
        {
            Instance = instance;
            instance?.Listen();
            if (instance?.ChannelProblem is { } problem)
                Write(true, $"! Qalum Desktop cannot be called to the front by a later start ({instance.Channel}): {problem}");
            return BuildAvaloniaApp().StartWithClassicDesktopLifetime(args);
        }
    }

    public static AppBuilder BuildAvaloniaApp() => AppBuilder.Configure<App>().UsePlatformDetect().LogToTrace();

    private static string Version =>
        typeof(Program).Assembly.GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion.Split('+')[0] ?? "";

    // UTF-8 without a BOM, as the CLI writes; with no handle (started without a console) nothing is written.
    private static void Write(bool error, string text)
    {
        AttachToTheCallersConsole(error);
        try
        {
            using var writer = new StreamWriter(error ? Console.OpenStandardError() : Console.OpenStandardOutput(), new UTF8Encoding(false)) { NewLine = "\n" };
            writer.WriteLine(text);
        }
        catch (IOException) { }
    }

    // A Windows GUI executable gets no standard handle when the CLI's output is a terminal (a pipe or a
    // file does arrive); it then writes to the CLI's console by attaching to it. Measured 2026-11-28: the
    // handle is 0 before AttachConsole and the console's afterwards.
    private static void AttachToTheCallersConsole(bool error)
    {
        if (!OperatingSystem.IsWindows()) return;
        var handle = GetStdHandle(error ? StdErrorHandle : StdOutputHandle);
        if (handle == 0 || handle == -1) AttachConsole(AttachParentProcess);
    }

    private const int StdOutputHandle = -11, StdErrorHandle = -12, AttachParentProcess = -1;
    [DllImport("kernel32.dll")] private static extern nint GetStdHandle(int which);
    [DllImport("kernel32.dll")] private static extern bool AttachConsole(int processId);
}
