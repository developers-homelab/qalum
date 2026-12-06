using System.Diagnostics;
using System.Runtime.InteropServices;
using Microsoft.Win32;
using Microsoft.Win32.SafeHandles;
using Qalum.Desktop.Services;
using Xunit.Abstractions;

namespace Qalum.Platform.Tests;

[CollectionDefinition("Platform runtime", DisableParallelization = true)]
public sealed class PlatformRuntimeCollection { }

/// <summary>
/// Opt-in OS integration checks. Linux only writes a unique XDG directory;
/// Windows restores exactly the original QalumDesktop Run value in finally.
/// </summary>
[Collection("Platform runtime")]
public sealed class PlatformRuntimeTests(ITestOutputHelper output)
{
    private const string RunKey = @"Software\Microsoft\Windows\CurrentVersion\Run";

    [PlatformRuntimeFact("linux")]
    public void LinuxAutoStartUsesIsolatedXdgDirectoryAndPreservesOtherEntries()
    {
        var testRoot = Path.GetFullPath(Environment.GetEnvironmentVariable("QALUM_DESKTOP_PLATFORM_TEST_ROOT")
            ?? Path.GetTempPath());
        var directory = Path.GetFullPath(Path.Combine(testRoot, "qalum-platform-runtime-" + Guid.NewGuid().ToString("N")));
        Assert.StartsWith(testRoot.TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar,
            directory, StringComparison.Ordinal);
        var originalConfig = Environment.GetEnvironmentVariable("XDG_CONFIG_HOME");
        Directory.CreateDirectory(Path.Combine(directory, "autostart"));
        var untouched = Path.Combine(directory, "autostart", "unrelated.desktop");
        File.WriteAllText(untouched, "[Desktop Entry]\nName=Untouched fixture\n");
        try
        {
            Environment.SetEnvironmentVariable("XDG_CONFIG_HOME", directory);
            var executable = Path.Combine(directory, "app with spaces", "Qalum.Desktop");
            var platform = new PlatformServices(executable);
            var registration = Path.Combine(directory, "autostart", "qalum-desktop.desktop");
            Assert.False(platform.GetAutoStart());
            platform.SetAutoStart(true);
            Assert.True(platform.GetAutoStart());
            Assert.Equal(AutoStartRegistration.LinuxDesktopEntry(executable), File.ReadAllText(registration));
            platform.SetAutoStart(false);
            Assert.False(platform.GetAutoStart());
            Assert.False(File.Exists(registration));
            Assert.Equal("[Desktop Entry]\nName=Untouched fixture\n", File.ReadAllText(untouched));
            output.WriteLine("Actual Linux SetAutoStart/GetAutoStart passed in a unique XDG directory; user profile untouched.");
        }
        finally
        {
            Environment.SetEnvironmentVariable("XDG_CONFIG_HOME", originalConfig);
            if (Directory.Exists(directory)) Directory.Delete(directory, recursive: true);
        }
    }

    [PlatformRuntimeFact("windows")]
    public void WindowsAutoStartWritesExactCommandAndRestoresOriginalRunValue()
    {
        if (!OperatingSystem.IsWindows()) return;
        bool existed;
        object? original;
        RegistryValueKind originalKind = RegistryValueKind.None;
        using (var key = Registry.CurrentUser.OpenSubKey(RunKey))
        {
            existed = key?.GetValueNames().Contains(AutoStartRegistration.Name, StringComparer.OrdinalIgnoreCase) == true;
            original = existed ? key!.GetValue(AutoStartRegistration.Name, null, RegistryValueOptions.DoNotExpandEnvironmentNames) : null;
            if (existed)
            {
                originalKind = key!.GetValueKind(AutoStartRegistration.Name);
                Assert.NotNull(original); // Do not mutate a value we cannot faithfully restore.
            }
        }
        var executable = Environment.GetEnvironmentVariable("QALUM_DESKTOP_PLATFORM_EXE")
            ?? Path.Combine(Path.GetTempPath(), "qalum-platform-runtime-" + Guid.NewGuid().ToString("N"), "Qalum Desktop.exe");
        var platform = new PlatformServices(executable);
        try
        {
            platform.SetAutoStart(true);
            Assert.True(platform.GetAutoStart());
            using (var key = Registry.CurrentUser.OpenSubKey(RunKey))
            {
                Assert.Equal(AutoStartRegistration.WindowsCommand(Path.GetFullPath(executable)),
                    key!.GetValue(AutoStartRegistration.Name, null, RegistryValueOptions.DoNotExpandEnvironmentNames));
                Assert.Equal(RegistryValueKind.String, key.GetValueKind(AutoStartRegistration.Name));
            }
            platform.SetAutoStart(false);
            Assert.False(platform.GetAutoStart());
            using (var key = Registry.CurrentUser.OpenSubKey(RunKey))
                Assert.DoesNotContain(AutoStartRegistration.Name, key!.GetValueNames(), StringComparer.OrdinalIgnoreCase);
        }
        finally
        {
            using var key = Registry.CurrentUser.CreateSubKey(RunKey);
            if (existed) key.SetValue(AutoStartRegistration.Name, original!, originalKind);
            else key.DeleteValue(AutoStartRegistration.Name, throwOnMissingValue: false);
            Assert.Equal(existed, key.GetValueNames().Contains(AutoStartRegistration.Name, StringComparer.OrdinalIgnoreCase));
            if (existed)
            {
                Assert.Equal(originalKind, key.GetValueKind(AutoStartRegistration.Name));
                Assert.Equal(original, key.GetValue(AutoStartRegistration.Name, null, RegistryValueOptions.DoNotExpandEnvironmentNames));
            }
            output.WriteLine("Original QalumDesktop Run value/kind restored; unrelated Run entries were never written.");
        }
    }

    [PlatformRuntimeFact("windows")]
    public async Task WindowsNativeNotificationHelperExitsSuccessfully()
    {
        if (!OperatingSystem.IsWindows()) return;
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(18));
        var platform = new PlatformServices(Environment.ProcessPath!);
        var operation = platform.NotifyAsync("Qalum Desktop 平台驗證", "原生通知 helper 測試；此測試不會驗證通知實際顯示。", timeout.Token);
        Process? helper = null;
        try
        {
            while (!operation.IsCompleted && helper is null)
            {
                var id = FindOwnPowerShellChild();
                if (id is not null)
                {
                    helper = Process.GetProcessById(id.Value);
                    _ = helper.Handle; // Keep a query handle so ExitCode remains available after process exit.
                    break;
                }
                await Task.Delay(20, timeout.Token);
            }
            Assert.NotNull(helper);
            await operation;
            await helper.WaitForExitAsync(timeout.Token);
            Assert.Equal(0, helper.ExitCode);
            output.WriteLine($"Own native notification helper PID {helper.Id} exited 0. Delivery/display is NOT asserted; verify visually in the GUI smoke.");
        }
        finally
        {
            // The helper was matched by this testhost's parent PID, never by a global process-name kill.
            if (helper is not null)
            {
                try { if (!helper.HasExited) helper.Kill(entireProcessTree: true); }
                finally { helper.Dispose(); }
            }
            await operation;
        }
    }

    private static int? FindOwnPowerShellChild()
    {
        using var snapshot = CreateToolhelp32Snapshot(0x00000002, 0); // TH32CS_SNAPPROCESS
        if (snapshot.IsInvalid) throw new System.ComponentModel.Win32Exception(Marshal.GetLastWin32Error());
        var entry = new ProcessEntry { Size = (uint)Marshal.SizeOf<ProcessEntry>() };
        if (!Process32FirstW(snapshot, ref entry)) return null;
        do
        {
            if (entry.ParentProcessId == Environment.ProcessId
                && string.Equals(entry.Executable, "powershell.exe", StringComparison.OrdinalIgnoreCase))
                return checked((int)entry.ProcessId);
        } while (Process32NextW(snapshot, ref entry));
        return null;
    }

    // Windows Tool Help process enumeration: only used to observe our notification helper's exit.
    [StructLayout(LayoutKind.Sequential, CharSet = CharSet.Unicode)]
    private struct ProcessEntry
    {
        public uint Size;
        public uint Usage;
        public uint ProcessId;
        public UIntPtr DefaultHeapId;
        public uint ModuleId;
        public uint ThreadCount;
        public uint ParentProcessId;
        public int BasePriority;
        public uint Flags;
        [MarshalAs(UnmanagedType.ByValTStr, SizeConst = 260)] public string? Executable;
    }

    [DllImport("kernel32.dll", SetLastError = true)]
    private static extern SafeFileHandle CreateToolhelp32Snapshot(uint flags, uint processId);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool Process32FirstW(SafeFileHandle snapshot, ref ProcessEntry entry);
    [DllImport("kernel32.dll", CharSet = CharSet.Unicode, ExactSpelling = true, SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool Process32NextW(SafeFileHandle snapshot, ref ProcessEntry entry);

    private sealed class PlatformRuntimeFactAttribute : FactAttribute
    {
        public PlatformRuntimeFactAttribute(string platform)
        {
            if (Environment.GetEnvironmentVariable("QALUM_DESKTOP_PLATFORM_SMOKE") != "1")
                Skip = "Set QALUM_DESKTOP_PLATFORM_SMOKE=1 to opt into reversible platform runtime checks.";
            else if ((platform == "windows" && !OperatingSystem.IsWindows())
                || (platform == "linux" && !OperatingSystem.IsLinux()))
                Skip = $"This runtime check requires {platform}.";
        }
    }
}
