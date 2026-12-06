using System.Security.Cryptography;
using System.Text;

namespace Qalum.Api;

/// <summary>Where the daemon listens, and the configuration directory it was derived from.</summary>
/// <param name="Address">A Unix socket path, or a local named pipe (<c>\\.\pipe\…</c>) on Windows.</param>
/// <param name="ConfigHome">The normalized configuration directory the endpoint was derived from.</param>
public sealed record DaemonEndpoint(string Address, string ConfigHome)
{
    public const string ConfigHomeVariable = "QALUM_CONFIG_HOME";
    private const string PipePrefix = @"\\.\pipe\";

    /// <summary>The endpoint for this process's environment (D8).</summary>
    public static DaemonEndpoint Resolve() =>
        Resolve(Environment.GetEnvironmentVariable, OperatingSystem.IsWindows(), OperatingSystem.IsLinux() ? 107 : 103);

    /// <summary>
    /// D8: the configuration directory is <c>QALUM_CONFIG_HOME</c> or <c>~/.qalum</c>, the Unix
    /// endpoint is <c>&lt;directory&gt;/run/daemon.sock</c> and the Windows endpoint is
    /// <c>\\.\pipe\qalum-daemon-&lt;scope&gt;</c>.
    /// </summary>
    /// <remarks>
    /// Nothing overrides the endpoint: the daemon serves only its local owner, one per configuration
    /// directory, so reaching another daemon means another <c>QALUM_CONFIG_HOME</c>.
    /// <c>QALUM_HOST</c> is only the server a <c>QALUM_TOKEN</c> API key belongs to (AUTH-092) and
    /// is never read here.
    /// </remarks>
    public static DaemonEndpoint Resolve(Func<string, string?> getenv, bool windows, int maxSocketPath = 103)
    {
        var home = ResolveConfigHome(getenv, windows);
        if (windows) return new DaemonEndpoint(PipePrefix + "qalum-daemon-" + Scope(home), home);
        var socket = home == "/" ? "/run/daemon.sock" : home + "/run/daemon.sock";
        if (Encoding.UTF8.GetByteCount(socket) > maxSocketPath)
            throw new DaemonEndpointException(DaemonEndpointProblem.SocketPathTooLong,
                $"the daemon socket path is {Encoding.UTF8.GetByteCount(socket)} bytes, over this platform's {maxSocketPath}-byte limit: {socket}; use a shorter {ConfigHomeVariable}",
                socket, Encoding.UTF8.GetByteCount(socket), maxSocketPath);
        return new DaemonEndpoint(socket, home);
    }

    /// <summary>
    /// The configuration directory exactly as the Go daemon computes it: <c>config.Home</c>, then
    /// <c>filepath.Abs</c> and <c>filepath.Clean</c> (no trailing separator, case unchanged).
    /// </summary>
    public static string ResolveConfigHome(Func<string, string?> getenv, bool windows)
    {
        var home = getenv(ConfigHomeVariable);
        if (string.IsNullOrEmpty(home))
        {
            // os.UserHomeDir: %USERPROFILE% on Windows, $HOME elsewhere.
            var user = getenv(windows ? "USERPROFILE" : "HOME");
            if (string.IsNullOrEmpty(user))
                throw new DaemonEndpointException(DaemonEndpointProblem.NoUserHome,
                    $"no user home directory ({(windows ? "%USERPROFILE%" : "$HOME")}); set {ConfigHomeVariable}", windows ? "%USERPROFILE%" : "$HOME");
            home = user + (windows ? @"\" : "/") + ".qalum";
        }
        if (!IsAbsolute(home, windows))
        {
            if (windows != OperatingSystem.IsWindows())
                throw new DaemonEndpointException(DaemonEndpointProblem.ConfigHomeNotAbsolute, $"{ConfigHomeVariable} must be an absolute path: {home}", home);
            home = Path.GetFullPath(home);
        }
        return Clean(home, windows);
    }

    /// <summary>The first four bytes of SHA-256 over the normalized directory, as lowercase hex (Go <c>SocketScope</c>).</summary>
    public static string Scope(string normalizedConfigHome) =>
        Convert.ToHexStringLower(SHA256.HashData(Encoding.UTF8.GetBytes(normalizedConfigHome)).AsSpan(0, 4));

    private static bool IsSeparator(char c, bool windows) => c == '/' || (windows && c == '\\');

    private static bool IsAbsolute(string path, bool windows)
    {
        if (!windows) return path.StartsWith('/');
        var volume = VolumeLength(path);
        if (volume == 0) return false;
        if (IsSeparator(path[0], true)) return true; // UNC
        return path.Length > volume && IsSeparator(path[volume], true);
    }

    // filepath.VolumeName for the forms a configuration directory takes: "C:" and \\host\share.
    private static int VolumeLength(string path)
    {
        if (path.Length >= 2 && path[1] == ':' && char.IsAsciiLetter(path[0])) return 2;
        if (path.Length >= 5 && IsSeparator(path[0], true) && IsSeparator(path[1], true) && !IsSeparator(path[2], true) && path[2] != '.' && path[2] != '?')
        {
            var hostEnd = 2;
            while (hostEnd < path.Length && !IsSeparator(path[hostEnd], true)) hostEnd++;
            if (hostEnd >= path.Length - 1) return 0;
            var shareEnd = hostEnd + 1;
            if (IsSeparator(path[shareEnd], true)) return 0;
            while (shareEnd < path.Length && !IsSeparator(path[shareEnd], true)) shareEnd++;
            return shareEnd;
        }
        return 0;
    }

    /// <summary>A port of Go's <c>filepath.Clean</c> for the given platform.</summary>
    public static string Clean(string path, bool windows)
    {
        var separator = windows ? '\\' : '/';
        var volumeLength = windows ? VolumeLength(path) : 0;
        var volume = path[..volumeLength];
        var rest = path[volumeLength..];
        if (windows) volume = volume.Replace('/', '\\');
        if (rest.Length == 0) return volumeLength > 1 && IsSeparator(path[0], windows) ? volume : volume + ".";
        var rooted = IsSeparator(rest[0], windows);
        var output = new StringBuilder();
        int read = 0, dotdot = 0, n = rest.Length;
        if (rooted) { output.Append(separator); read = 1; dotdot = 1; }
        while (read < n)
        {
            if (IsSeparator(rest[read], windows)) read++;
            else if (rest[read] == '.' && (read + 1 == n || IsSeparator(rest[read + 1], windows))) read++;
            else if (rest[read] == '.' && rest[read + 1] == '.' && (read + 2 == n || IsSeparator(rest[read + 2], windows)))
            {
                read += 2;
                if (output.Length > dotdot)
                {
                    output.Length--;
                    while (output.Length > dotdot && output[^1] != separator) output.Length--;
                    if (output.Length > dotdot && output[^1] == separator) output.Length--;
                }
                else if (!rooted)
                {
                    if (output.Length > 0) output.Append(separator);
                    output.Append("..");
                    dotdot = output.Length;
                }
            }
            else
            {
                if ((rooted && output.Length != 1) || (!rooted && output.Length != 0)) output.Append(separator);
                for (; read < n && !IsSeparator(rest[read], windows); read++) output.Append(rest[read]);
            }
        }
        if (output.Length == 0) output.Append('.');
        return volume + output;
    }
}

public enum DaemonEndpointProblem { SocketPathTooLong, NoUserHome, ConfigHomeNotAbsolute }

/// <summary>
/// The environment does not name a usable daemon endpoint. The message is English; a user interface words it from
/// <see cref="Problem"/> and <see cref="Details"/>: the socket path, its length and the limit (SocketPathTooLong), the
/// variable that is not set (NoUserHome), or the relative directory (ConfigHomeNotAbsolute).
/// </summary>
public sealed class DaemonEndpointException(DaemonEndpointProblem problem, string message, params object[] details) : Exception(message)
{
    public DaemonEndpointProblem Problem { get; } = problem;
    public IReadOnlyList<object> Details { get; } = details;
}
