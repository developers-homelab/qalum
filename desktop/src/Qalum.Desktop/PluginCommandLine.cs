using System.Text.Json;
using System.Text.Json.Serialization;

namespace Qalum.Desktop;

/// <summary>What <c>qalum-desktop</c> does with its arguments.</summary>
public enum LaunchAction
{
    /// <summary>Started directly (a shortcut, a launcher, the autostart entry): open the window.</summary>
    OpenWindow,
    /// <summary>The CLI asks for the plugin's metadata: print it and exit 0 without starting the UI.</summary>
    PrintMetadata,
    /// <summary><c>qalum desktop --help</c>: print the usage line and exit 0.</summary>
    PrintUsage,
    /// <summary><c>qalum desktop</c>: start Desktop again without arguments, away from the terminal, and exit 0.</summary>
    Detach,
    /// <summary><c>qalum desktop</c> with anything else: print the error to stderr and exit 2.</summary>
    UsageError
}

/// <summary>The decision for one set of arguments: the action, the text to print and the exit code.</summary>
public sealed record Launch(LaunchAction Action, string Output = "", int ExitCode = 0);

/// <summary>
/// V7: Desktop is the CLI plugin <c>qalum-desktop</c>. The CLI runs a plugin with its own arguments, so
/// the first argument is the plugin name (<c>desktop</c>), or <c>qalum-cli-plugin-metadata</c> when the CLI
/// lists plugins. Anything else is a direct start and opens the window as before (including <c>--minimized</c>).
/// </summary>
public static class PluginCommandLine
{
    public const string MetadataCommand = "qalum-cli-plugin-metadata";
    public const string PluginName = "desktop";
    public const string SchemaVersion = "0.1.0";
    /// <summary>English: the CLI's fallback language (CD-064), used when <see cref="ShortDescriptions"/> has none for the CLI's language.</summary>
    public const string ShortDescription = "Open Qalum Desktop";
    /// <summary>V8: the description in each CLI language (keys are the CLI's language tags); the CLI picks the one it speaks.</summary>
    public static readonly Descriptions ShortDescriptions = new("Open Qalum Desktop", "開啟 Qalum Desktop", "Qalum Desktop を開く");
    public const string Usage = "Usage: qalum desktop    Open Qalum Desktop and return to the terminal";

    public static Launch Parse(IReadOnlyList<string> args, string version)
    {
        if (args.Count == 0) return new(LaunchAction.OpenWindow);
        if (args[0] == MetadataCommand) return new(LaunchAction.PrintMetadata, Metadata(version));
        // The CLI hands over its own arguments unchanged (CD-129), so its global flags may come
        // before the plugin name: `qalum --lang ja desktop`.
        var name = SkipCliGlobalFlags(args);
        if (name >= args.Count || args[name] != PluginName) return new(LaunchAction.OpenWindow);
        var rest = args.Skip(name + 1).ToArray();
        if (rest.Length == 0) return new(LaunchAction.Detach);
        if (rest.Length == 1 && rest[0] is "--help" or "-h") return new(LaunchAction.PrintUsage, Usage);
        return new(LaunchAction.UsageError, $"✗ qalum desktop takes no arguments: {string.Join(' ', rest)}\n\n{Usage}", 2);
    }

    /// <summary>
    /// The index after the CLI's global flags (internal/cli/commands/global_flags.go: <c>--lang</c> with a value,
    /// <c>--interactive</c> and <c>--no-interactive</c> with an optional <c>=value</c>). Anything else stops the scan.
    /// </summary>
    private static int SkipCliGlobalFlags(IReadOnlyList<string> args)
    {
        var i = 0;
        while (i < args.Count)
        {
            var a = args[i];
            if (a == "--lang") { i += 2; continue; }
            if (a.StartsWith("--lang=", StringComparison.Ordinal)
                || a is "--interactive" or "--no-interactive"
                || a.StartsWith("--interactive=", StringComparison.Ordinal)
                || a.StartsWith("--no-interactive=", StringComparison.Ordinal)) { i++; continue; }
            break;
        }
        return i;
    }

    /// <summary>
    /// The metadata the CLI reads: <c>SchemaVersion</c>, <c>Version</c>, <c>ShortDescription</c>, <c>ShortDescriptions</c>.
    /// The default encoder writes non-ASCII as <c>\uXXXX</c>, so the line is plain ASCII whatever code page stdout uses.
    /// <c>Version</c> carries no <c>v</c> (CD-129, as qalum-compose): the assembly's informational version is
    /// <c>v&lt;version&gt;</c>, so the prefix is dropped here.
    /// </summary>
    public static string Metadata(string version) =>
        JsonSerializer.Serialize(new PluginMetadata(SchemaVersion, version.StartsWith('v') ? version[1..] : version,
            ShortDescription, ShortDescriptions));

    private sealed record PluginMetadata(string SchemaVersion, string Version, string ShortDescription, Descriptions ShortDescriptions);

    /// <summary><c>ShortDescriptions</c>: one entry per CLI language tag, in the CLI's order (en, zh-TW, ja).</summary>
    public sealed record Descriptions(
        [property: JsonPropertyName("en")] string En,
        [property: JsonPropertyName("zh-TW")] string ZhTw,
        [property: JsonPropertyName("ja")] string Ja);
}
