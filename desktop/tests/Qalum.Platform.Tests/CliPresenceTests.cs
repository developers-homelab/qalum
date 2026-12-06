using Qalum.Desktop.Services;

namespace Qalum.Platform.Tests;

/// <summary>D9: the CLI is looked for on the PATH by file existence only; it is never executed.</summary>
public sealed class CliPresenceTests
{
    [Fact]
    public void FindsTheInstalledCliOnThePathNotNextToDesktop()
    {
        var windows = OperatingSystem.IsWindows();
        var root = Path.Combine(Path.GetTempPath(), "qalum-cli-presence-" + Guid.NewGuid().ToString("N"));
        var installed = Path.Combine(root, "installed");
        Directory.CreateDirectory(installed);
        try
        {
            // Never run: an empty file is enough, which also proves the check only looks.
            File.WriteAllText(Path.Combine(installed, CliPresence.ExecutableName(windows)), "");
            // A relative entry would search the working directory; it is skipped, as are blanks and quotes.
            var found = CliPresence.Locate(["relative-bin", "", null, Path.Combine(root, "empty"), "\"" + installed + "\""], windows);
            Assert.Equal(Path.Combine(installed, CliPresence.ExecutableName(windows)), found);
            // Nothing else is searched: not the working directory, not Desktop's own directory.
            Assert.Null(CliPresence.Locate([Path.Combine(root, "empty")], windows));
            Assert.Null(CliPresence.Locate([AppContext.BaseDirectory], windows));
        }
        finally { Directory.Delete(root, recursive: true); }
    }

    [Fact]
    public void WindowsLooksForTheExeAndOtherPlatformsForThePlainName()
    {
        Assert.Equal("qalum.exe", CliPresence.ExecutableName(windows: true));
        Assert.Equal("qalum", CliPresence.ExecutableName(windows: false));
        // The instruction is in Desktop's current language; each catalogue words it.
        Assert.Equal(Qalum.Desktop.Localization.Text.Current["cli.missing"], CliPresence.MissingMessage);
        Assert.Equal("找不到 qalum CLI，請執行 Qalum 安裝程式。", Qalum.Desktop.Localization.Text.Lookup("zh-TW", "cli.missing"));
        Assert.Equal("The qalum CLI was not found; run the Qalum installer.", Qalum.Desktop.Localization.Text.Lookup("en", "cli.missing"));
    }
}
