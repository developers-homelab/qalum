using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// D1/D7: Desktop is a plugin. It reaches qalum only through the daemon API: no process of the CLI,
/// no daemon start. The only processes Desktop may start are the platform's own (browser, notification)
/// and Desktop itself, without arguments, for `qalum desktop` (V7).
/// </summary>
public sealed class PluginBoundaryTests
{
    private static readonly string[] PlatformProcessFiles = [Path.Combine("Qalum.Desktop", "Services", "PlatformServices.cs")];

    [Fact]
    public void OnlyPlatformServicesStartsProcessesAndNoneOfThemIsQalum()
    {
        var src = Path.Combine(DesktopRoot(), "src");
        var sources = Directory.EnumerateFiles(src, "*.cs", SearchOption.AllDirectories)
            .Where(f => !f.Contains($"{Path.DirectorySeparatorChar}obj{Path.DirectorySeparatorChar}") && !f.Contains($"{Path.DirectorySeparatorChar}bin{Path.DirectorySeparatorChar}"))
            .ToArray();
        Assert.NotEmpty(sources);
        foreach (var file in sources)
        {
            var text = File.ReadAllText(file);
            var relative = Path.GetRelativePath(src, file);
            if (!PlatformProcessFiles.Contains(relative))
                Assert.False(text.Contains("Process.Start") || text.Contains("ProcessStartInfo"), $"{relative} starts a process; Desktop talks to qalum only through the daemon API.");
            Assert.DoesNotContain("QalumCli", text);
            Assert.DoesNotContain("BundledCli", text);
        }
        var platform = File.ReadAllText(Path.Combine(src, PlatformProcessFiles[0]));
        Assert.DoesNotContain("qalum\"", platform);
        Assert.DoesNotContain("qalum.exe", platform);
    }

    private static string DesktopRoot()
    {
        for (var directory = new DirectoryInfo(AppContext.BaseDirectory); directory is not null; directory = directory.Parent)
            if (File.Exists(Path.Combine(directory.FullName, "Qalum.Desktop.slnx"))) return directory.FullName;
        throw new DirectoryNotFoundException("Qalum.Desktop.slnx not found above the test output.");
    }
}
