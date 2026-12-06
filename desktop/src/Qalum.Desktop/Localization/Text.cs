using System.ComponentModel;
using System.Globalization;
using System.Text.Json;

namespace Qalum.Desktop.Localization;

/// <summary>
/// The languages Desktop speaks: the CLI's and the console's (<c>en</c>, <c>zh-TW</c>, <c>ja</c>; CD-060, CN-076).
/// </summary>
public static class Languages
{
    public const string English = "en";
    public const string TraditionalChinese = "zh-TW";
    public const string Japanese = "ja";

    /// <summary>In the picker's order, as the console lists them.</summary>
    public static IReadOnlyList<string> All { get; } = [English, TraditionalChinese, Japanese];

    public static bool IsKnown(string? tag) => tag is not null && All.Contains(tag);

    /// <summary>Each language's name in that language, as the picker shows it whatever the current language.</summary>
    public static string NativeName(string tag) => tag switch
    {
        TraditionalChinese => "繁體中文",
        Japanese => "日本語",
        _ => "English"
    };

    /// <summary>
    /// The language to use: the one saved in Desktop's preferences, otherwise the operating system's display
    /// language the way the console reads the browser's (<c>zh…</c> is zh-TW, <c>ja…</c> is ja), otherwise English.
    /// Desktop is a plugin: it cannot read the CLI's <c>language</c> setting, so it keeps its own (as the console does).
    /// </summary>
    public static string Resolve(string? saved, CultureInfo system)
    {
        if (IsKnown(saved)) return saved!;
        var name = system.Name;
        if (name.StartsWith("zh", StringComparison.OrdinalIgnoreCase)) return TraditionalChinese;
        if (name.StartsWith("ja", StringComparison.OrdinalIgnoreCase)) return Japanese;
        return English;
    }
}

/// <summary>
/// Desktop's interface text: one flat catalogue per language (<c>Localization/&lt;tag&gt;.json</c>, embedded), looked up
/// by key. A key missing from a language falls back to English for that message only (as CD-064). Templates take
/// positional arguments (<c>{0}</c>); an argument that is a <see cref="Message"/> is rendered in the current language.
/// Changing the language updates every text bound with <see cref="TExtension"/> and raises <see cref="LanguageChanged"/>
/// for text the view models compute.
/// </summary>
public sealed class Text
{
    private static readonly IReadOnlyDictionary<string, IReadOnlyDictionary<string, string>> Catalogs =
        Languages.All.ToDictionary(tag => tag, Load);
    private readonly Dictionary<string, TextEntry> entries = new(StringComparer.Ordinal);

    private Text() { }

    /// <summary>The one instance the interface reads.</summary>
    public static Text Current { get; } = new();

    public string Language { get; private set; } = Languages.English;

    /// <summary>Raised after <see cref="Language"/> changed, on the thread that changed it.</summary>
    public event Action? LanguageChanged;

    /// <summary>The text of <paramref name="key"/> in the current language.</summary>
    public string this[string key] => Lookup(Language, key);

    /// <summary>Switches the language. Unknown tags are refused rather than silently showing English.</summary>
    public void Use(string language)
    {
        if (!Languages.IsKnown(language)) throw new ArgumentException($"Unknown language: {language}", nameof(language));
        if (language == Language) return;
        Language = language;
        TextEntry[] current;
        lock (entries) current = [.. entries.Values];
        foreach (var entry in current) entry.Refresh();
        LanguageChanged?.Invoke();
    }

    /// <summary>The text of <paramref name="key"/> in the current language, with its arguments filled in.</summary>
    public static string T(string key, params object?[] args) => Current.Format(key, args);

    public string Format(string key, params object?[] args)
    {
        var template = this[key];
        if (args.Length == 0) return template;
        var rendered = args.Select(a => a is Message message ? message.ToString() : a).ToArray();
        return string.Format(CultureInfo.InvariantCulture, template, rendered);
    }

    /// <summary>The bindable text of one key (shared by every binding of it; it notifies when the language changes).</summary>
    public TextEntry Entry(string key)
    {
        lock (entries)
        {
            if (!entries.TryGetValue(key, out var entry)) entries[key] = entry = new TextEntry(this, key);
            return entry;
        }
    }

    public static string Lookup(string language, string key) =>
        Catalogs.TryGetValue(language, out var catalogue) && catalogue.TryGetValue(key, out var text) ? text
            : Catalogs[Languages.English].TryGetValue(key, out var english) ? english
            : key;

    /// <summary>One language's catalogue, as shipped.</summary>
    public static IReadOnlyDictionary<string, string> Catalogue(string language) => Catalogs[language];

    private static IReadOnlyDictionary<string, string> Load(string language)
    {
        var name = $"Qalum.Desktop.Localization.{language}.json";
        using var stream = typeof(Text).Assembly.GetManifestResourceStream(name)
            ?? throw new InvalidOperationException($"The {language} catalogue ({name}) is not embedded.");
        return JsonSerializer.Deserialize<Dictionary<string, string>>(stream)
            ?? throw new InvalidOperationException($"The {language} catalogue is empty.");
    }
}

/// <summary>One key's text in the current language, for bindings (<see cref="TExtension"/>).</summary>
public sealed class TextEntry : INotifyPropertyChanged
{
    private readonly Text owner;

    internal TextEntry(Text owner, string key) { this.owner = owner; Key = key; }

    public string Key { get; }
    public string Value => owner[Key];
    public event PropertyChangedEventHandler? PropertyChanged;
    internal void Refresh() => PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(Value)));
}

/// <summary>
/// A text kept as its key and arguments and rendered when shown, so a notice or status raised in one language is
/// shown in the next one after a switch (the console's deferred message). <see cref="Plain(string)"/> holds text
/// that has no key, such as the daemon's or the operating system's own words, and is shown as it is.
/// </summary>
public sealed class Message
{
    private readonly string key;
    private readonly object?[] args;

    public Message(string key, params object?[] args) { this.key = key; this.args = args; }

    public static Message Empty { get; } = Plain("");
    public static Message Plain(string text) => new("", text);

    /// <summary>The catalogue key; empty for plain text.</summary>
    public string Key => key;
    public bool IsEmpty => key.Length == 0 && string.IsNullOrEmpty(args.FirstOrDefault() as string);
    public override string ToString() => key.Length == 0 ? args.FirstOrDefault()?.ToString() ?? "" : Text.T(key, args);
}
