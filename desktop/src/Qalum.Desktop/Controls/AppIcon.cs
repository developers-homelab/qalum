using Avalonia;
using Avalonia.Controls;
using Avalonia.Media;

namespace Qalum.Desktop.Controls;

/// <summary>Consistent native line icons, using the console's 24-unit icon grid.</summary>
public sealed class AppIcon : Control
{
    public static readonly StyledProperty<string> KindProperty = AvaloniaProperty.Register<AppIcon, string>(nameof(Kind), "tunnels");
    public static readonly StyledProperty<IBrush?> ForegroundProperty = TextBlock.ForegroundProperty.AddOwner<AppIcon>();
    public string Kind { get => GetValue(KindProperty); set => SetValue(KindProperty, value); }
    public IBrush? Foreground { get => GetValue(ForegroundProperty); set => SetValue(ForegroundProperty, value); }
    private static readonly Dictionary<string, Geometry> Icons = new(StringComparer.Ordinal)
    {
        ["tunnels"] = Geometry.Parse("M3 7H20 M16 3L20 7L16 11 M21 17H4 M8 13L4 17L8 21"),
        ["connections"] = Geometry.Parse("M8 3H16L20 7V21H4V3Z M8 3V9H16V3 M8 15H16 M8 18H14"),
        ["folders"] = Geometry.Parse("M3 7V20H21V7H12L9 4H3V7Z"),
        ["stacks"] = Geometry.Parse("M12 3L22 8L12 13L2 8Z M3 12L12 17L21 12 M3 16L12 21L21 16"),
        ["remote"] = Geometry.Parse("M3 4H21V17H3Z M8 21H16 M12 17V21 M9 8L6 11L9 14 M15 8L18 11L15 14"),
        ["servers"] = Geometry.Parse("M3 3H21V10H3Z M3 14H21V21H3Z M7 6V7 M7 17V18 M11 6H17 M11 17H17"),
        ["settings"] = Geometry.Parse("M9 3H15L16 6L19 7L22 12L19 17L16 18L15 21H9L8 18L5 17L2 12L5 7L8 6Z M15 12A3 3 0 1 1 9 12A3 3 0 1 1 15 12")
    };
    static AppIcon() => AffectsRender<AppIcon>(KindProperty, ForegroundProperty);
    public AppIcon() { Width = 18; Height = 18; IsHitTestVisible = false; }
    public override void Render(DrawingContext context)
    {
        if (!Icons.TryGetValue(Kind, out var geometry)) return;
        using (context.PushTransform(Matrix.CreateScale(Bounds.Width / 24, Bounds.Height / 24)))
            context.DrawGeometry(null, new Pen(Foreground ?? Brushes.SlateGray, 1.65, lineCap: PenLineCap.Round, lineJoin: PenLineJoin.Round), geometry);
    }
}
