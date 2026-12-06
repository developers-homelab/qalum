using System.Xml.Linq;
using Qalum.Desktop.Services;

namespace Qalum.Platform.Tests;

public sealed class PlatformTests
{
    [Theory]
    [InlineData("https://qalum.example.com/console?name=a%20b", true)]
    [InlineData("http://127.0.0.1:4653/login?c=one-time", true)]
    [InlineData("http://localhost:4653/", true)]
    [InlineData("file:///tmp/private", false)]
    [InlineData("javascript:alert(1)", false)]
    [InlineData("mailto:person@example.com", false)]
    [InlineData("/relative", false)]
    [InlineData("https://example.com\n--argument", false)]
    [InlineData("https://", false)]
    [InlineData(null, false)]
    public void BrowserRejectsNonWebTargets(string? url, bool accepted) =>
        Assert.Equal(accepted, PlatformServices.IsSafeBrowserUrl(url));

    /// <summary>"在檔案總管中顯示" hands the file manager only an existing file with an absolute path, nothing it could read as more.</summary>
    [Fact]
    public void OnlyAnExistingAbsoluteFileIsShownInTheFileManager()
    {
        WithTempDirectory(directory =>
        {
            var file = Path.Combine(directory, "qalum-compose.yaml");
            Assert.False(PlatformServices.IsRevealablePath(file));
            File.WriteAllText(file, "name: shop\n");
            Assert.True(PlatformServices.IsRevealablePath(file));
            Assert.False(PlatformServices.IsRevealablePath("qalum-compose.yaml"));
            Assert.False(PlatformServices.IsRevealablePath(directory));
            Assert.False(PlatformServices.IsRevealablePath(file + "\n--argument"));
            Assert.False(PlatformServices.IsRevealablePath(null));
            Assert.Throws<ArgumentException>(() => new PlatformServices(Path.Combine(directory, "desktop")).RevealInFileManager("relative.yaml"));
        });
    }

    [Fact]
    public void MissingAndPartialSettingsKeepOptInDefaults()
    {
        WithTempDirectory(directory =>
        {
            var store = new SettingsStore(directory);
            Assert.False(store.Load().AutoStart);
            Assert.True(store.Load().NotificationsEnabled);
            Assert.False(store.Load().StartMinimized);
            File.WriteAllText(store.FilePath, "{\"NotificationsEnabled\":false}");
            var settings = store.Load();
            Assert.False(settings.NotificationsEnabled);
            Assert.False(settings.AutoStart);
            Assert.True(settings.CloseToTray);
        });
    }

    [Fact]
    public void PreferencesRoundTripAndSaveLeavesNoTemporaryFiles()
    {
        WithTempDirectory(directory =>
        {
            var store = new SettingsStore(directory);
            var preferences = new DesktopSettings(false, true, false, true);
            store.Save(preferences);
            Assert.Equal(preferences, store.Load());
            store.Save(preferences with { AutoStart = false });
            Assert.False(store.Load().AutoStart);
            Assert.Single(Directory.GetFiles(directory));
        });
    }

    [Fact]
    public void CorruptSettingsFallBackWithoutOverwritingUserFile()
    {
        WithTempDirectory(directory =>
        {
            var store = new SettingsStore(directory);
            File.WriteAllText(store.FilePath, "broken-json");
            Assert.Equal(new DesktopSettings(), store.Load());
            Assert.Equal("broken-json", File.ReadAllText(store.FilePath));
        });
    }

    [Fact]
    public void AppearancePersistsAndInvalidValuesKeepSafeDefaults()
    {
        WithTempDirectory(directory =>
        {
            var store = new SettingsStore(directory);
            store.Save(new DesktopSettings(Daylight: "dusk", Motion: false));
            Assert.Equal("dusk", store.Load().Daylight);
            Assert.False(store.Load().Motion);
            File.WriteAllText(store.FilePath, "{\"Daylight\":null,\"Motion\":false}");
            var loaded = store.Load();
            Assert.Equal("auto", loaded.Daylight);
            Assert.False(loaded.Motion);
        });
    }

    [Fact]
    public void StartupBuildersPreserveSpecialCharactersWithoutScriptExecution()
    {
        var executable = Path.GetFullPath(Path.Combine("build output", "Qalum & Desktop"));
        Assert.Equal($"\"{executable}\" --minimized", AutoStartRegistration.WindowsCommand(executable));
        var plist = XDocument.Parse(AutoStartRegistration.MacLaunchAgent(executable));
        var arguments = plist.Descendants("array").Single().Elements("string").Select(x => x.Value).ToArray();
        Assert.Equal([executable, "--minimized"], arguments);
        Assert.Contains("Qalum &amp; Desktop", plist.ToString());
        var entry = AutoStartRegistration.LinuxDesktopEntry(executable);
        Assert.Contains("--minimized\n", entry);
        Assert.Contains("Terminal=false", entry);
    }

    [Fact]
    public void LinuxDesktopExecEscapesBothStringAndArgumentLayers()
    {
        var executable = Path.GetFullPath("cost$100%`quoted\"app");
        var entry = AutoStartRegistration.LinuxDesktopEntry(executable);
        Assert.Contains("\\\\$100%%\\\\`quoted\\\\\"app", entry);
    }

    [Theory]
    [InlineData("relative-app")]
    [InlineData("/path\nInjected=1")]
    public void StartupBuildersRejectRelativeOrInjectedPaths(string path)
    {
        Assert.Throws<ArgumentException>(() => AutoStartRegistration.WindowsCommand(path));
        Assert.Throws<ArgumentException>(() => AutoStartRegistration.MacLaunchAgent(path));
        Assert.Throws<ArgumentException>(() => AutoStartRegistration.LinuxDesktopEntry(path));
    }

    private static void WithTempDirectory(Action<string> action)
    {
        var directory = Path.Combine(Path.GetTempPath(), "qalum-platform-tests-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(directory);
        try { action(directory); }
        finally { Directory.Delete(directory, recursive: true); }
    }
}
