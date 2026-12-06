using System.Diagnostics;
using System.Globalization;
using Avalonia;
using Avalonia.Controls;
using Avalonia.Media;
using Avalonia.Media.Imaging;
using Avalonia.Platform;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Desktop.Scenery;

namespace Qalum.Desktop.Controls;

/// <summary>
/// Frameless Taiwanese pangolin burrow scene driven by the resolved four-time phase
/// (dawn, day, dusk, night). Pure Avalonia DrawingContext rendering with layered PNG
/// assets, minute-granularity solar tracking, and gentle motion that pauses whenever
/// the control or window is hidden, minimised, or has motion disabled.
/// </summary>
public sealed class BurrowScene : Control
{
    public static readonly StyledProperty<string> DaylightProperty = AvaloniaProperty.Register<BurrowScene, string>(nameof(Daylight), "auto");
    public static readonly StyledProperty<bool> MotionProperty = AvaloniaProperty.Register<BurrowScene, bool>(nameof(Motion), true);

    public string Daylight { get => GetValue(DaylightProperty); set => SetValue(DaylightProperty, value); }
    public bool Motion { get => GetValue(MotionProperty); set => SetValue(MotionProperty, value); }
    public bool IsAnimationRunning => _timer.IsEnabled;

    /// <summary>Where the solar phase is calculated; replaced by tests.</summary>
    public Func<DateTimeOffset, GeoPoint?> Locate { get; set; } = SystemTimeZoneLocation.Locate;

    /// <summary>Clock source; replaced by tests.</summary>
    public Func<DateTimeOffset> Now { get; set; } = () => DateTimeOffset.Now;

    /// <summary>The most recently resolved phase ("dawn", "day", "dusk", or "night").</summary>
    public string ResolvedPhase { get; private set; } = "day";

    /// <summary>Raised whenever the resolved phase changes (either by choice or twilight transition).</summary>
    public event Action<string>? PhaseChanged;

    private const double StageWidthUnits = 986.0;
    private const double StageHeightUnits = 900.0;
    private const double BurrowTopUnits = 175.0;
    private const double BurrowHeightUnits = 725.0;

    private static readonly Dictionary<string, (Bitmap Backdrop, Bitmap Pangolin)> Layers = new(StringComparer.Ordinal);
    private static readonly (double X, double Y, double R, double Phase)[] Stars =
    [
        (0.08, 0.16, 1.0, 0.0), (0.18, 0.34, 0.85, 1.2), (0.29, 0.14, 1.1, 2.3),
        (0.41, 0.28, 0.9, 0.7), (0.53, 0.18, 1.0, 1.8), (0.64, 0.32, 0.85, 2.9),
        (0.75, 0.15, 1.0, 0.4), (0.87, 0.24, 0.9, 2.1), (0.94, 0.16, 0.85, 1.1)
    ];
    private static readonly (double X, double Y, double R, double Phase)[] StageStars =
    [
        (440.0, 114.0, 4.2, 0.3), (736.0, 110.0, 3.8, 1.5),
        (492.0, 212.0, 3.4, 2.4), (852.0, 166.0, 3.4, 0.9)
    ];

    private readonly DispatcherTimer _timer;
    private readonly DispatcherTimer _minuteTimer;
    private readonly Stopwatch _clock = new();
    private double _elapsed;
    private Window? _window;
    private readonly List<Visual> _ancestors = [];
    private bool _attached;

    static BurrowScene() => AffectsRender<BurrowScene>(DaylightProperty, MotionProperty);

    public BurrowScene()
    {
        IsHitTestVisible = false;
        _timer = new DispatcherTimer { Interval = TimeSpan.FromMilliseconds(1000d / 15) };
        _timer.Tick += (_, _) =>
        {
            _elapsed += Math.Min(_clock.Elapsed.TotalSeconds, 0.25);
            _clock.Restart();
            InvalidateVisual();
        };
        _minuteTimer = new DispatcherTimer { Interval = TimeSpan.FromMinutes(1) };
        _minuteTimer.Tick += (_, _) => { RefreshPhase(); InvalidateVisual(); };
    }

    /// <summary>Recomputes the active phase from <see cref="Daylight"/>, <see cref="Now"/> and <see cref="Locate"/>.</summary>
    public string RefreshPhase()
    {
        var now = Now();
        GeoPoint? location = Daylight == "auto" ? Locate(now) : null;
        var next = Solar.ResolvePhase(Daylight, now, location);
        if (!string.Equals(next, ResolvedPhase, StringComparison.Ordinal))
        {
            ResolvedPhase = next;
            PhaseChanged?.Invoke(next);
        }
        return next;
    }

    protected override void OnAttachedToVisualTree(VisualTreeAttachmentEventArgs e)
    {
        base.OnAttachedToVisualTree(e);
        _attached = true;
        _window = TopLevel.GetTopLevel(this) as Window;
        _ancestors.AddRange(this.GetVisualAncestors());
        foreach (var ancestor in _ancestors) ancestor.PropertyChanged += WindowChanged;
        RefreshPhase();
        SyncAnimation();
    }

    protected override void OnDetachedFromVisualTree(VisualTreeAttachmentEventArgs e)
    {
        _attached = false;
        foreach (var ancestor in _ancestors) ancestor.PropertyChanged -= WindowChanged;
        _ancestors.Clear();
        _window = null;
        SyncAnimation();
        base.OnDetachedFromVisualTree(e);
    }

    protected override void OnPropertyChanged(AvaloniaPropertyChangedEventArgs change)
    {
        base.OnPropertyChanged(change);
        if (change.Property == DaylightProperty) RefreshPhase();
        if (change.Property == MotionProperty || change.Property == IsVisibleProperty) SyncAnimation();
    }

    private void WindowChanged(object? sender, AvaloniaPropertyChangedEventArgs e)
    {
        if (e.Property == Window.WindowStateProperty || e.Property == IsVisibleProperty) SyncAnimation();
    }

    private void SyncAnimation()
    {
        var shown = _attached && IsVisible && _ancestors.All(visual => visual.IsVisible) && _window?.WindowState != WindowState.Minimized;
        if (shown) { if (!_minuteTimer.IsEnabled) _minuteTimer.Start(); }
        else _minuteTimer.Stop();

        if (shown && Motion)
        {
            if (!_timer.IsEnabled) { _clock.Restart(); _timer.Start(); }
        }
        else
        {
            _timer.Stop();
            _clock.Stop();
        }
        InvalidateVisual();
    }

    public override void Render(DrawingContext context)
    {
        base.Render(context);
        if (Bounds.Width <= 0 || Bounds.Height <= 0) return;

        var phase = RefreshPhase();
        var rect = new Rect(0, 0, Bounds.Width, Bounds.Height);
        var stage = ComputeStageRect(rect);

        DrawSky(context, rect, phase);
        DrawCelestial(context, stage, phase);
        DrawBurrow(context, stage, phase);
    }

    private static Rect ComputeStageRect(Rect rect)
    {
        var aspect = StageWidthUnits / StageHeightUnits;
        var stageHeight = Math.Max(1.0, rect.Height - 6.0);
        var stageWidth = stageHeight * aspect;
        if (stageWidth > rect.Width * 0.94)
        {
            stageWidth = rect.Width * 0.94;
            stageHeight = stageWidth / aspect;
        }
        var stageX = rect.Width >= stageWidth * 1.8
            ? rect.Width - stageWidth - 22.0
            : (rect.Width - stageWidth) / 2.0;
        var stageY = rect.Height - stageHeight - 2.0;
        return new Rect(stageX, stageY, stageWidth, stageHeight);
    }

    private void DrawSky(DrawingContext context, Rect rect, string phase)
    {
        var (top, mid, low) = phase switch
        {
            "dawn" => (Color.Parse("#c2d4e8"), Color.Parse("#e1e1eb"), Color.Parse("#f2dfd1")),
            "dusk" => (Color.Parse("#2d2545"), Color.Parse("#4d3857"), Color.Parse("#6e4c5c")),
            "night" => (Color.Parse("#0a152a"), Color.Parse("#132544"), Color.Parse("#1b3459")),
            _ => (Color.Parse("#a7d6f5"), Color.Parse("#cde8fa"), Color.Parse("#e3f2fc"))
        };
        var sky = new LinearGradientBrush
        {
            StartPoint = new RelativePoint(0.5, 0, RelativeUnit.Relative),
            EndPoint = new RelativePoint(0.5, 1, RelativeUnit.Relative),
            GradientStops = [new GradientStop(top, 0), new GradientStop(mid, 0.58), new GradientStop(low, 1)]
        };
        context.FillRectangle(sky, rect);

        // Subtle horizon ground strip along the lower edge so the burrow feels grounded.
        var horizonColor = phase is "night" or "dusk"
            ? Color.FromArgb(64, 6, 12, 24)
            : Color.FromArgb(22, 14, 37, 54);
        var horizon = new LinearGradientBrush
        {
            StartPoint = new RelativePoint(0.5, 0, RelativeUnit.Relative),
            EndPoint = new RelativePoint(0.5, 1, RelativeUnit.Relative),
            GradientStops = [new GradientStop(Colors.Transparent, 0), new GradientStop(horizonColor, 1)]
        };
        var horizonH = rect.Height * 0.17;
        context.FillRectangle(horizon, new Rect(0, rect.Height - horizonH, rect.Width, horizonH));

        if (phase == "night")
        {
            foreach (var (sx, sy, sr, sp) in Stars)
            {
                var alpha = Motion ? (byte)(110 + 110 * (0.5 + 0.5 * Math.Sin(_elapsed * 1.4 + sp))) : (byte)175;
                context.DrawEllipse(new SolidColorBrush(Color.FromArgb(alpha, 220, 236, 255)), null,
                    new Point(rect.Width * sx, rect.Height * sy), sr, sr);
            }
        }
    }

    private void DrawCelestial(DrawingContext context, Rect stage, string phase)
    {
        var s = stage.Width / StageWidthUnits;
        Point Pt(double x, double y) => new(stage.X + x * s, stage.Y + y * s);
        var glowPulse = Motion ? 1.0 + 0.04 * Math.Sin(_elapsed * 0.9) : 1.0;

        if (phase == "night")
        {
            var moonCenter = Pt(595.0, 148.0);
            var haloR = 148.0 * s * glowPulse;
            var halo = new RadialGradientBrush
            {
                GradientStops =
                [
                    new GradientStop(Color.FromArgb(88, 232, 241, 255), 0),
                    new GradientStop(Color.FromArgb(26, 142, 183, 214), 0.48),
                    new GradientStop(Color.FromArgb(0, 142, 183, 214), 1)
                ]
            };
            context.DrawEllipse(halo, null, moonCenter, haloR, haloR);

            // True geometric crescent moon opening upper-right (matching Web SVG and concept draft).
            var outerR = 50.0 * s;
            var innerR = 41.5 * s;
            var innerCenter = new Point(moonCenter.X + 21.65 * s, moonCenter.Y - 12.5 * s);
            var outer = new EllipseGeometry(new Rect(moonCenter.X - outerR, moonCenter.Y - outerR, outerR * 2, outerR * 2));
            var inner = new EllipseGeometry(new Rect(innerCenter.X - innerR, innerCenter.Y - innerR, innerR * 2, innerR * 2));
            var crescent = new CombinedGeometry(GeometryCombineMode.Exclude, outer, inner);
            context.DrawGeometry(new SolidColorBrush(Color.Parse("#f8f1d6")), null, crescent);

            foreach (var (sx, sy, sr, sp) in StageStars)
            {
                var alpha = Motion ? (byte)(120 + 115 * (0.5 + 0.5 * Math.Sin(_elapsed * 1.5 + sp))) : (byte)190;
                context.DrawEllipse(new SolidColorBrush(Color.FromArgb(alpha, 220, 236, 255)), null,
                    Pt(sx, sy), Math.Max(0.8, sr * s), Math.Max(0.8, sr * s));
            }
            return;
        }

        var (cx, cy, coreR, haloBaseR, coreColor, haloMid) = phase switch
        {
            "dawn" => (555.0, 365.0, 56.0, 220.0, Color.Parse("#fff4d6"), Color.FromArgb(130, 255, 213, 148)),
            "dusk" => (555.0, 385.0, 62.0, 235.0, Color.Parse("#ffe0ad"), Color.FromArgb(140, 242, 155, 114)),
            _ => (555.0, 152.0, 46.0, 145.0, Color.Parse("#fff2c6"), Color.FromArgb(115, 255, 231, 158))
        };
        var sunCenter = Pt(cx, cy);
        var sunHaloR = haloBaseR * s * glowPulse;
        var sunHalo = new RadialGradientBrush
        {
            GradientStops =
            [
                new GradientStop(haloMid, 0),
                new GradientStop(Color.FromArgb(0, haloMid.R, haloMid.G, haloMid.B), 1)
            ]
        };
        context.DrawEllipse(sunHalo, null, sunCenter, sunHaloR, sunHaloR);
        var discR = coreR * s;
        context.DrawEllipse(new SolidColorBrush(coreColor), null, sunCenter, discR, discR);
    }

    private void DrawBurrow(DrawingContext context, Rect stage, string phase)
    {
        var (backdrop, pangolin) = LoadLayers(phase);
        var s = stage.Width / StageWidthUnits;
        var dest = new Rect(stage.X, stage.Y + BurrowTopUnits * s, stage.Width, BurrowHeightUnits * s);
        var source = new Rect(0, 0, backdrop.PixelSize.Width, backdrop.PixelSize.Height);

        context.DrawImage(backdrop, source, dest);

        var breathe = Motion
            ? (phase == "day" ? Math.Sin(_elapsed * 0.95) * 1.1 : Math.Sin(_elapsed * 1.15) * 1.8)
            : 0.0;
        var pangolinDest = new Rect(dest.X, dest.Y + breathe, dest.Width, dest.Height);
        context.DrawImage(pangolin, source, pangolinDest);

        if (phase == "day")
            DrawSleepingZzz(context, dest);
        else if (phase == "dusk")
            DrawDuskWakeMarks(context, dest);
    }

    private void DrawSleepingZzz(DrawingContext context, Rect dest)
    {
        var drift = Motion ? (_elapsed * 0.32) % 1.0 : 0.35;
        var typeface = new Typeface(FontFamily.Default, FontStyle.Normal, FontWeight.Bold);
        var glyphs = new[] { ("z", 0.0, 9.0), ("Z", 0.33, 11.0), ("Z", 0.66, 13.0) };
        foreach (var (text, offset, size) in glyphs)
        {
            var t = (drift + offset) % 1.0;
            var alpha = (byte)(Math.Sin(t * Math.PI) * 225);
            if (alpha < 12) continue;
            var formatted = new FormattedText(text, CultureInfo.InvariantCulture, FlowDirection.LeftToRight,
                typeface, size, new SolidColorBrush(Color.FromArgb(alpha, 255, 246, 224)));
            var x = dest.X + dest.Width * (0.61 + t * 0.07);
            var y = dest.Y + dest.Height * (0.47 - t * 0.12);
            context.DrawText(formatted, new Point(x, y));
        }
    }

    private void DrawDuskWakeMarks(DrawingContext context, Rect dest)
    {
        var pulse = Motion ? 0.65 + 0.35 * Math.Sin(_elapsed * 2.2) : 0.92;
        var pen = new Pen(new SolidColorBrush(Color.FromArgb((byte)(pulse * 240), 255, 243, 218)), Math.Max(1.6, dest.Width * 0.008), lineCap: PenLineCap.Round);
        var sx = dest.X + dest.Width * 0.72;
        var sy = dest.Y + dest.Height * 0.48;
        var u = dest.Width * 0.032;
        context.DrawLine(pen, new Point(sx - u * 0.55, sy - u * 0.35), new Point(sx - u * 0.85, sy - u * 1.15));
        context.DrawLine(pen, new Point(sx + u * 0.20, sy - u * 0.55), new Point(sx + u * 0.35, sy - u * 1.38));
        context.DrawLine(pen, new Point(sx + u * 0.80, sy - u * 0.15), new Point(sx + u * 1.45, sy - u * 0.75));
    }

    private static (Bitmap Backdrop, Bitmap Pangolin) LoadLayers(string phase)
    {
        if (phase is not ("dawn" or "day" or "dusk" or "night")) phase = "day";
        if (!Layers.TryGetValue(phase, out var pair))
        {
            using var backdropStream = AssetLoader.Open(new Uri($"avares://Qalum.Desktop/Assets/burrow/{phase}-backdrop.png"));
            using var pangolinStream = AssetLoader.Open(new Uri($"avares://Qalum.Desktop/Assets/burrow/{phase}-pangolin.png"));
            pair = (new Bitmap(backdropStream), new Bitmap(pangolinStream));
            Layers[phase] = pair;
        }
        return pair;
    }
}
