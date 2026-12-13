using Avalonia;
using Avalonia.Media;
using Avalonia.Styling;

namespace Qalum.Desktop.Services;

/// <summary>Resolved console surfaces from tokens.semantic.css and lighting.ts.</summary>
public static class AppearanceService
{
    private static readonly string[] Names =
    ["Ground", "Surface", "Raised", "Sunken", "Hover", "Nav", "Selected", "Line", "Text", "Muted", "Loud", "Accent", "OnAccent", "Ok", "Danger", "Brass", "HeroBackground"];

    private static readonly Dictionary<string, string[]> Palettes = new(StringComparer.Ordinal)
    {
        ["dawn"] = ["#eff5fb", "#fcfeff", "#f4f7fb", "#eaf0f7", "#e7eff7", "#fcfeff", "#e9f1f8", "#d3dfe9", "#1e364a", "#4c6478", "#122638", "#245d82", "#ffffff", "#226e4e", "#ac3432", "#7a5b38", "#e2e8f2"],
        ["day"] = ["#f3f7fb", "#fcfeff", "#f5f8fc", "#edf3f8", "#e8f1f8", "#fcfeff", "#e7f0f7", "#d8e3ed", "#173448", "#456275", "#0e2536", "#166284", "#ffffff", "#1f6d4d", "#ac3432", "#755734", "#d6ecfb"],
        ["dusk"] = ["#281929", "#352137", "#3d2b41", "#241728", "#49364e", "#332036", "#4c3748", "#5a405b", "#f0eaf6", "#bfb6cf", "#ffffff", "#f2be96", "#1f1a2b", "#8ed9b3", "#ff9f94", "#e8bf90", "#352b4a"],
        ["night"] = ["#101b2e", "#182940", "#20334d", "#0f1d32", "#29405d", "#14243b", "#25394f", "#30445e", "#e6eff8", "#aac0d9", "#f7fbff", "#8eb7d6", "#0f1d30", "#8ed7b0", "#ff9e92", "#dfc193", "#11223d"]
    };

    public static void Apply(Application application, string phase)
    {
        ArgumentNullException.ThrowIfNull(application);
        if (phase is null || !Palettes.TryGetValue(phase, out var colors))
        {
            phase = "day";
            colors = Palettes["day"];
        }
        application.RequestedThemeVariant = phase is "dusk" or "night" ? ThemeVariant.Dark : ThemeVariant.Light;
        for (var index = 0; index < Names.Length; index++)
            application.Resources[Names[index]] = new SolidColorBrush(Color.Parse(colors[index]));
        application.Resources["ThemeAccentColor"] = Color.Parse(colors[11]);
        application.Resources["SystemAccentColor"] = Color.Parse(colors[11]);
    }
}
