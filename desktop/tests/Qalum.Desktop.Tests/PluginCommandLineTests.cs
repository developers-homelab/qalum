using System.Text.Json;
using Avalonia.Headless.XUnit;
using Avalonia.Platform;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>V7: qalum-desktop is a CLI plugin; its arguments decide between the metadata, the CLI's `desktop` and a direct start.</summary>
public sealed class PluginCommandLineTests
{
    [Fact]
    public void MetadataIsTheJsonTheCliReadsAndNeedsNoWindow()
    {
        var launch = PluginCommandLine.Parse(["qalum-cli-plugin-metadata"], "v0.8.0-dev");
        Assert.Equal(LaunchAction.PrintMetadata, launch.Action);
        Assert.Equal(0, launch.ExitCode);
        // The assembly says v0.8.0-dev; the metadata's Version carries no v (CD-129), like qalum-compose's.
        Assert.Equal("{\"SchemaVersion\":\"0.1.0\",\"Version\":\"0.8.0-dev\",\"ShortDescription\":\"Open Qalum Desktop\","
            + "\"ShortDescriptions\":{\"en\":\"Open Qalum Desktop\",\"zh-TW\":\"\\u958B\\u555F Qalum Desktop\",\"ja\":\"Qalum Desktop \\u3092\\u958B\\u304F\"}}", launch.Output);
        Assert.All(launch.Output, c => Assert.True(c < 128)); // ASCII whatever code page stdout uses
        using var json = JsonDocument.Parse(launch.Output);
        Assert.Equal(["SchemaVersion", "Version", "ShortDescription", "ShortDescriptions"], json.RootElement.EnumerateObject().Select(p => p.Name));
        // V8: the CLI picks the description by its language tag; ShortDescription stays the English fallback.
        var descriptions = json.RootElement.GetProperty("ShortDescriptions");
        Assert.Equal(["en", "zh-TW", "ja"], descriptions.EnumerateObject().Select(p => p.Name));
        Assert.Equal("Open Qalum Desktop", descriptions.GetProperty("en").GetString());
        Assert.Equal("開啟 Qalum Desktop", descriptions.GetProperty("zh-TW").GetString());
        Assert.Equal("Qalum Desktop を開く", descriptions.GetProperty("ja").GetString());
        Assert.Equal("Open Qalum Desktop", json.RootElement.GetProperty("ShortDescription").GetString());
    }

    [Fact]
    public void TheCliRunsThePluginWithItsNameFirstAndDesktopThenReturns()
    {
        var launch = PluginCommandLine.Parse(["desktop"], "v1");
        Assert.Equal(LaunchAction.Detach, launch.Action);
        Assert.Equal(0, launch.ExitCode);
        Assert.Equal("", launch.Output);
    }

    // The CLI hands over its own arguments, global flags included (CD-129).
    [Theory]
    [InlineData("--lang", "ja", "desktop")]
    [InlineData("--lang=zh-TW", "desktop")]
    [InlineData("--no-interactive", "desktop")]
    [InlineData("--interactive=false", "--lang", "en", "desktop")]
    public void TheCliGlobalFlagsBeforeTheNameStillMeanTheCliRanThePlugin(params string[] args)
    {
        Assert.Equal(LaunchAction.Detach, PluginCommandLine.Parse(args, "v1").Action);
        Assert.Equal(LaunchAction.PrintUsage, PluginCommandLine.Parse([.. args, "--help"], "v1").Action);
        Assert.Equal(LaunchAction.UsageError, PluginCommandLine.Parse([.. args, "status"], "v1").Action);
    }

    [Theory]
    [InlineData("--lang", "ja")]
    [InlineData("--lang")]
    [InlineData("--no-interactive", "--minimized")]
    public void GlobalFlagsWithoutTheNameAreADirectStart(params string[] args) =>
        Assert.Equal(LaunchAction.OpenWindow, PluginCommandLine.Parse(args, "v1").Action);

    [Theory]
    [InlineData("--help")]
    [InlineData("-h")]
    public void DesktopHelpPrintsOneUsageLine(string flag)
    {
        var launch = PluginCommandLine.Parse(["desktop", flag], "v1");
        Assert.Equal(LaunchAction.PrintUsage, launch.Action);
        Assert.Equal(0, launch.ExitCode);
        Assert.StartsWith("Usage: qalum desktop", launch.Output);
        Assert.DoesNotContain('\n', launch.Output);
    }

    [Theory]
    [InlineData("status")]
    [InlineData("quit")]
    [InlineData("--minimized")]
    [InlineData("--help", "extra")]
    [InlineData("-h", "-h")]
    [InlineData("--HELP")]
    public void AnythingElseAfterDesktopIsAUsageErrorWithExitTwo(params string[] rest)
    {
        var launch = PluginCommandLine.Parse(["desktop", .. rest], "v1");
        Assert.Equal(LaunchAction.UsageError, launch.Action);
        Assert.Equal(2, launch.ExitCode);
        Assert.Contains(string.Join(' ', rest), launch.Output);
        Assert.EndsWith(PluginCommandLine.Usage, launch.Output);
    }

    [Theory]
    [InlineData]
    [InlineData("--minimized")]
    [InlineData("Desktop")]
    [InlineData("something")]
    public void ADirectStartOpensTheWindow(params string[] args)
    {
        var launch = PluginCommandLine.Parse(args, "v1");
        Assert.Equal(LaunchAction.OpenWindow, launch.Action);
        Assert.Equal(0, launch.ExitCode);
    }

    /// <summary>Only the published file is renamed (qalum-desktop); the assembly and its resource URIs keep their name.</summary>
    [AvaloniaFact]
    public void TheAssemblyKeepsItsNameSoItsResourcesStillResolve()
    {
        Assert.Equal("Qalum.Desktop", typeof(App).Assembly.GetName().Name);
        Assert.True(AssetLoader.Exists(new Uri("avares://Qalum.Desktop/Assets/qalum.ico")));
        Assert.True(AssetLoader.Exists(new Uri("avares://Qalum.Desktop/Assets/qalum-mark.png")));
        foreach (var phase in new[] { "dawn", "day", "dusk", "night" })
        {
            Assert.True(AssetLoader.Exists(new Uri($"avares://Qalum.Desktop/Assets/burrow/{phase}-backdrop.png")), phase + "-backdrop");
            Assert.True(AssetLoader.Exists(new Uri($"avares://Qalum.Desktop/Assets/burrow/{phase}-pangolin.png")), phase + "-pangolin");
        }
    }
}
