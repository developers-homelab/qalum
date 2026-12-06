namespace Qalum.Desktop.Services;

/// <summary>
/// D9: whether the qalum CLI is installed on this system. Desktop is a plugin of the CLI: it never
/// ships, embeds or runs the CLI, and never assumes the CLI sits next to its own executable. Putting the
/// CLI on the system is the installer's job; Desktop only looks for the file on the PATH (on Windows
/// also the user and machine PATH an installer may have changed after this process started), the way
/// Docker Desktop looks for docker.exe. The file is checked for existence only; it is never executed.
/// </summary>
public static class CliPresence
{
    public static string MissingMessage => Qalum.Desktop.Localization.Text.T("cli.missing");

    public static string ExecutableName(bool windows) => windows ? "qalum.exe" : "qalum";

    /// <summary>The installed CLI's path, or null.</summary>
    public static string? Locate() => Locate(SystemSearchPath(), OperatingSystem.IsWindows());

    /// <summary>
    /// The search itself, with its inputs explicit. Relative entries are skipped so neither the working
    /// directory nor Desktop's own directory is ever searched by accident.
    /// </summary>
    public static string? Locate(IEnumerable<string?> searchPath, bool windows)
    {
        foreach (var directory in searchPath)
        {
            if (string.IsNullOrWhiteSpace(directory)) continue;
            var trimmed = directory.Trim().Trim('"');
            if (!Path.IsPathFullyQualified(trimmed)) continue;
            var candidate = Path.Combine(trimmed, ExecutableName(windows));
            if (File.Exists(candidate)) return Path.GetFullPath(candidate);
        }
        return null;
    }

    private static IEnumerable<string?> SystemSearchPath()
    {
        var lists = new List<string?> { Environment.GetEnvironmentVariable("PATH") };
        if (OperatingSystem.IsWindows())
        {
            lists.Add(Environment.GetEnvironmentVariable("PATH", EnvironmentVariableTarget.User));
            lists.Add(Environment.GetEnvironmentVariable("PATH", EnvironmentVariableTarget.Machine));
        }
        var seen = new HashSet<string>(OperatingSystem.IsWindows() ? StringComparer.OrdinalIgnoreCase : StringComparer.Ordinal);
        foreach (var list in lists)
        {
            if (string.IsNullOrEmpty(list)) continue;
            foreach (var entry in list.Split(Path.PathSeparator))
            {
                var expanded = OperatingSystem.IsWindows() ? Environment.ExpandEnvironmentVariables(entry) : entry;
                if (seen.Add(expanded)) yield return expanded;
            }
        }
    }
}
