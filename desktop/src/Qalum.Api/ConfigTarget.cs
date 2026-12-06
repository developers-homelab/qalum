namespace Qalum.Api;

/// <summary>
/// Which config a configuration call reads or writes: API 1.2's <c>dir</c> and <c>scope</c> (CD-090 … CD-093).
/// <see cref="User"/> (no <c>dir</c>) is the user config only, as in API 1.1. With a directory, reads merge its local
/// config with the user config and each row says its <c>source</c>; <see cref="Local"/> and <see cref="Global"/> read or
/// write one of the two, as the CLI's <c>--local</c> and <c>--global</c> do.
/// </summary>
public sealed record ConfigTarget
{
    public const string LocalScope = "local";
    public const string GlobalScope = "global";

    /// <summary>An absolute directory to walk up from (the daemon finds the root); null for the user config only.</summary>
    public string? Dir { get; init; }
    /// <summary><see cref="LocalScope"/>, <see cref="GlobalScope"/>, or null (merged reads; writes as CD-093 decides).</summary>
    public string? Scope { get; init; }

    public static ConfigTarget User { get; } = new();
    public static ConfigTarget Merged(string dir) => new() { Dir = Absolute(dir) };
    public static ConfigTarget Local(string dir) => new() { Dir = Absolute(dir), Scope = LocalScope };
    public static ConfigTarget Global(string dir) => new() { Dir = Absolute(dir), Scope = GlobalScope };

    /// <summary>The query string (with its <c>?</c>) for this target, or empty for <see cref="User"/>.</summary>
    public string Query()
    {
        if (Dir is null) return "";
        var query = "?dir=" + Uri.EscapeDataString(Dir);
        return Scope is null ? query : query + "&scope=" + Uri.EscapeDataString(Scope);
    }

    private static string Absolute(string dir)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(dir);
        // The daemon refuses a relative directory (400 bad_request); Desktop only ever has absolute ones.
        if (!Path.IsPathFullyQualified(dir)) throw new ArgumentException("The directory must be an absolute path.", nameof(dir));
        return dir;
    }
}
