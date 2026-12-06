using System.Text.Json;

namespace Qalum.Desktop.Services;

public sealed record DesktopSettings(
    bool NotificationsEnabled = true,
    bool StartMinimized = false,
    bool CloseToTray = true,
    bool AutoStart = false,
    string Daylight = "auto",
    bool Motion = true,
    string? Language = null,
    string[]? Folders = null)
{
    /// <summary>Folder paths compare as the file system does: without case on Windows and macOS.</summary>
    public static StringComparer PathComparer { get; } = OperatingSystem.IsLinux() ? StringComparer.Ordinal : StringComparer.OrdinalIgnoreCase;

    /// <summary>
    /// An unknown language is no choice: the system's display language decides (<see cref="Qalum.Desktop.Localization.Languages.Resolve"/>).
    /// Folders (the roots of local configs Desktop shows) keep their order; a path that is not absolute, or one already
    /// listed, is dropped. Desktop keeps only the paths: what is in them is the daemon's to read.
    /// </summary>
    public DesktopSettings Validated() => this with
    {
        Daylight = Daylight is "auto" or "dawn" or "day" or "dusk" or "night" ? Daylight : "auto",
        Language = Qalum.Desktop.Localization.Languages.IsKnown(Language) ? Language : null,
        Folders = Folders?.Where(f => !string.IsNullOrWhiteSpace(f) && Path.IsPathFullyQualified(f)).Distinct(PathComparer).ToArray()
    };
}

/// <summary>Desktop preferences only. This store never opens the CLI's credential files.</summary>
public sealed class SettingsStore
{
    private static readonly JsonSerializerOptions JsonOptions = new() { WriteIndented = true };
    public string DirectoryPath { get; }
    public string FilePath => Path.Combine(DirectoryPath, "settings.json");

    public SettingsStore(string? directory = null)
    {
        DirectoryPath = Path.GetFullPath(directory ?? DefaultDirectory());
    }

    /// <summary>The preferences directory: <c>QALUM_DESKTOP_HOME</c>, or the user's own application data directory.</summary>
    public static string DefaultDirectory() =>
        Environment.GetEnvironmentVariable("QALUM_DESKTOP_HOME")
            ?? Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Qalum", "Desktop");

    public DesktopSettings Load()
    {
        try
        {
            return File.Exists(FilePath)
                ? (JsonSerializer.Deserialize<DesktopSettings>(File.ReadAllText(FilePath), JsonOptions) ?? new()).Validated()
                : new();
        }
        catch (JsonException) { return new(); }
        catch (IOException) { return new(); }
        catch (UnauthorizedAccessException) { return new(); }
    }

    public void Save(DesktopSettings settings)
    {
        ArgumentNullException.ThrowIfNull(settings);
        Directory.CreateDirectory(DirectoryPath);
        var temporary = Path.Combine(DirectoryPath, $".settings-{Guid.NewGuid():N}.tmp");
        try
        {
            File.WriteAllText(temporary, JsonSerializer.Serialize(settings.Validated(), JsonOptions));
            File.Move(temporary, FilePath, overwrite: true);
        }
        finally
        {
            if (File.Exists(temporary)) File.Delete(temporary);
        }
    }
}
