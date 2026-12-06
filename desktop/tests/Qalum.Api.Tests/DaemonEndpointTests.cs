using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

/// <summary>
/// D8, pinned as input → endpoint. The expected scopes were computed independently (SHA-256 over the
/// UTF-8 of the normalized directory, first four bytes, lowercase hex) and are meant to be checked
/// against Go's <c>daemon.SocketScope</c> with the same inputs. Both platforms are exercised on any OS.
/// </summary>
public sealed class DaemonEndpointTests
{
    private static Func<string, string?> Env(params (string Name, string Value)[] values) =>
        name => values.FirstOrDefault(v => v.Name == name).Value;

    [Theory]
    [InlineData(@"C:\Users\me\.qalum", @"C:\Users\me\.qalum", "6e444bb9")]
    [InlineData(@"C:\Users\me\.qalum\", @"C:\Users\me\.qalum", "6e444bb9")]
    [InlineData(@"C:/Users/me/.qalum", @"C:\Users\me\.qalum", "6e444bb9")]
    [InlineData(@"C:\Users\me\work\..\.\.qalum", @"C:\Users\me\.qalum", "6e444bb9")]
    [InlineData(@"C:\Users\Me\.Qalum", @"C:\Users\Me\.Qalum", "3ec9ecdb")]
    [InlineData(@"D:\", @"D:\", "25176a62")]
    [InlineData(@"\\server\share\qalum\", @"\\server\share\qalum", "d25b1274")]
    [InlineData("C:\\Users\\王小明\\.qalum", "C:\\Users\\王小明\\.qalum", "0e6ca1dd")]
    public void WindowsPipeIsNamedByTheScopeOfTheNormalizedConfigHome(string configHome, string normalized, string scope)
    {
        var endpoint = DaemonEndpoint.Resolve(Env(("QALUM_CONFIG_HOME", configHome)), windows: true);
        Assert.Equal(normalized, endpoint.ConfigHome);
        Assert.Equal(scope, DaemonEndpoint.Scope(normalized));
        Assert.Equal(@"\\.\pipe\qalum-daemon-" + scope, endpoint.Address);
    }

    [Fact]
    public void WindowsDefaultsToDotQalumInTheUserProfile()
    {
        var endpoint = DaemonEndpoint.Resolve(Env(("USERPROFILE", @"C:\Users\me")), windows: true);
        Assert.Equal(@"C:\Users\me\.qalum", endpoint.ConfigHome);
        Assert.Equal(@"\\.\pipe\qalum-daemon-6e444bb9", endpoint.Address);
    }

    [Theory]
    [InlineData("/home/me/.qalum", "/home/me/.qalum/run/daemon.sock")]
    [InlineData("/home/me/.qalum/", "/home/me/.qalum/run/daemon.sock")]
    [InlineData("/home/me//work/../.qalum", "/home/me/.qalum/run/daemon.sock")]
    [InlineData("/", "/run/daemon.sock")]
    public void UnixSocketLivesInTheConfigHome(string configHome, string socket)
    {
        var endpoint = DaemonEndpoint.Resolve(Env(("QALUM_CONFIG_HOME", configHome)), windows: false);
        Assert.Equal(socket, endpoint.Address);
    }

    [Fact]
    public void UnixDefaultsToDotQalumInHome()
    {
        var endpoint = DaemonEndpoint.Resolve(Env(("HOME", "/home/me")), windows: false);
        Assert.Equal("/home/me/.qalum", endpoint.ConfigHome);
        Assert.Equal("/home/me/.qalum/run/daemon.sock", endpoint.Address);
    }

    [Fact]
    public void UnixSocketPathOverThePlatformLimitSuggestsAShorterConfigHome()
    {
        var home = "/" + new string('a', 100);
        var error = Assert.Throws<DaemonEndpointException>(() => DaemonEndpoint.Resolve(Env(("QALUM_CONFIG_HOME", home)), windows: false, maxSocketPath: 103));
        Assert.Contains("QALUM_CONFIG_HOME", error.Message);
        Assert.DoesNotContain("QALUM_HOST", error.Message);
        Assert.Equal(DaemonEndpointProblem.SocketPathTooLong, error.Problem);
        Assert.Equal<object>([home + "/run/daemon.sock", (home + "/run/daemon.sock").Length, 103], error.Details);
    }

    [Theory]
    [InlineData(true, "npipe:////./pipe/custom")]
    [InlineData(true, "unix:///tmp/p.sock")]
    [InlineData(true, "https://qalum.example.com")]
    [InlineData(false, "unix:///tmp/p.sock")]
    [InlineData(false, "unix://relative.sock")]
    [InlineData(false, "npipe:////./pipe/custom")]
    [InlineData(false, "qalum.example.com")]
    public void QalumHostNeverChangesTheEndpoint(bool windows, string host)
    {
        // QALUM_HOST is only the server a QALUM_TOKEN API key belongs to (AUTH-092). The daemon serves
        // its local owner, one per configuration directory, so that directory alone decides the endpoint.
        var home = windows ? @"C:\Users\me\.qalum" : "/home/me/.qalum";
        var without = DaemonEndpoint.Resolve(Env(("QALUM_CONFIG_HOME", home)), windows);
        var with = DaemonEndpoint.Resolve(Env(("QALUM_HOST", host), ("QALUM_CONFIG_HOME", home)), windows);
        Assert.Equal(without, with);
        Assert.Equal(windows ? @"\\.\pipe\qalum-daemon-6e444bb9" : "/home/me/.qalum/run/daemon.sock", with.Address);
    }

    [Fact]
    public void MissingHomeDirectoryIsAnErrorThatNamesTheVariable()
    {
        var error = Assert.Throws<DaemonEndpointException>(() => DaemonEndpoint.Resolve(Env(), windows: false));
        Assert.Contains("QALUM_CONFIG_HOME", error.Message);
        Assert.Equal(DaemonEndpointProblem.NoUserHome, error.Problem);
        Assert.Equal<object>(["$HOME"], error.Details);
    }

    [Fact]
    public void RelativeConfigHomeIsMadeAbsoluteOnThisPlatform()
    {
        var windows = OperatingSystem.IsWindows();
        // Decouple relative-path resolution from deep CI runner paths; the 103-byte Unix limit is tested separately above.
        var endpoint = DaemonEndpoint.Resolve(Env(("QALUM_CONFIG_HOME", "relative-home")), windows, maxSocketPath: int.MaxValue);
        Assert.Equal(Path.GetFullPath("relative-home"), endpoint.ConfigHome);
    }

    [Theory]
    [InlineData("a/b/../c", false, "a/c")]
    [InlineData("../../a", false, "../../a")]
    [InlineData("a/..", false, ".")]
    [InlineData("/..", false, "/")]
    [InlineData("", false, ".")]
    [InlineData(@"C:", true, "C:.")]
    [InlineData(@"C:\a\\b\.\..", true, @"C:\a")]
    public void CleanMatchesGoFilepathClean(string input, bool windows, string expected) =>
        Assert.Equal(expected, DaemonEndpoint.Clean(input, windows));
}
