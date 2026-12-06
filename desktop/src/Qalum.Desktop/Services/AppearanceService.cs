using Avalonia;
using Avalonia.Media;
using Avalonia.Styling;

namespace Qalum.Desktop.Services;

/// <summary>Exact Qalum four-time semantic palette synced 1-to-1 with web/console/src/styles/tokens.semantic.css.</summary>
public static class AppearanceService
{
    private static readonly string[] Names =
    ["Ground", "Surface", "Raised", "Sunken", "Hover", "Nav", "Selected", "Line", "Text", "Muted", "Loud", "Accent", "OnAccent", "Ok", "Danger", "Brass", "HeroBackground"];

    private static readonly Dictionary<string, string[]> Palettes = new(StringComparer.Ordinal)
    {
        ["dawn"] = ["#eef3f8", "#ffffff", "#f4f7fb", "#e6eef6", "#dfe9f3", "#e3edf6", "#d3e4f2", "#ccd9e6", "#1e364a", "#4c6478", "#122638", "#245d82", "#ffffff", "#226e4e", "#ac3432", "#7a5b38", "#e2e8f2"],
        ["day"] = ["#e9f4fc", "#ffffff", "#f2f8fd", "#e1f0fa", "#d8ebf8", "#dfeffa", "#cde5f7", "#c7dff0", "#173448", "#456275", "#0e2536", "#166284", "#ffffff", "#1f6d4d", "#ac3432", "#755734", "#d6ecfb"],
        ["dusk"] = ["#232033", "#2e2a42", "#36324d", "#1d1a2b", "#403b59", "#1c192a", "#443d5e", "#4b4466", "#f0eaf6", "#bfb6cf", "#ffffff", "#f2be96", "#1f1a2b", "#8ed9b3", "#ff9f94", "#e8bf90", "#352b4a"],
        ["night"] = ["#13233b", "#1a2e4c", "#21395c", "#0f1d32", "#29456e", "#101d32", "#28446c", "#2f496e", "#e6eff8", "#aac0d9", "#f7fbff", "#8eb7d6", "#0f1d30", "#8ed7b0", "#ff9e92", "#dfc193", "#11223d"]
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
