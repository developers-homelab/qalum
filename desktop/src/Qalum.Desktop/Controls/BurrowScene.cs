using System.Diagnostics;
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
/// (dawn, day, dusk, night). Pure Avalonia DrawingContext landscape rendering with transparent animal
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
    public double PhaseProgress { get; private set; } = .5;

    /// <summary>Raised whenever the resolved phase changes (either by choice or twilight transition).</summary>
    public event Action<string>? PhaseChanged;

    private static readonly Dictionary<string, Bitmap> Pangolins = new(StringComparer.Ordinal);
    private static readonly Dictionary<string, Geometry> Paths = new(StringComparer.Ordinal);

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
        PhaseProgress = .5;
        if (Daylight is not ("dawn" or "day" or "dusk" or "night"))
        {
            if (location is { } point)
            {
                var (elevation, hour) = Solar.SolarPosition(now.ToUnixTimeMilliseconds(), point.Latitude, point.Longitude);
                PhaseProgress = next switch { "dawn" => (elevation + Solar.Twilight) / (2 * Solar.Twilight), "dusk" => (Solar.Twilight - elevation) / (2 * Solar.Twilight), "day" => (hour + 90) / 180, _ => (hour >= 0 ? hour - 90 : hour + 270) / 180 };
            }
            else
            {
                var hour = now.TimeOfDay.TotalHours;
                PhaseProgress = next switch { "dawn" => (hour - 5) / 3, "day" => (hour - 8) / 9, "dusk" => (hour - 17) / 4, _ => (hour >= 21 ? hour - 21 : hour + 3) / 8 };
            }
            PhaseProgress = Math.Clamp(PhaseProgress, 0, 1);
        }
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
        DrawPanorama(context, new Rect(0, 0, Bounds.Width, Bounds.Height), RefreshPhase());
    }

    private void DrawPanorama(DrawingContext context, Rect rect, string phase)
    {
        // Same landscape vocabulary as the console HabitatPanorama: one sky,
        // layered hills and an integrated bank, without a pasted illustration.
        var (sky, haze, far, mid, near, clay, earth, sand, shade) = HabitatLight.At(phase, PhaseProgress);
        var skyBrush = new LinearGradientBrush { StartPoint = new RelativePoint(.5, 0, RelativeUnit.Relative), EndPoint = new RelativePoint(.5, 1, RelativeUnit.Relative), GradientStops = [new GradientStop(Color.Parse(sky), 0), new GradientStop(Color.Parse(haze), 1)] };
        context.FillRectangle(skyBrush, rect);
        var orb = new Point(rect.Width * .86, rect.Height * .23);
        var glowColor = phase == "night" ? Color.FromArgb(96, 168, 210, 255) : Color.FromArgb(110, 255, 232, 178);
        var glow = new RadialGradientBrush { GradientStops = [new GradientStop(glowColor, 0), new GradientStop(Colors.Transparent, 1)] };
        context.DrawEllipse(glow, null, orb, 65, 65);
        if (phase == "night")
        {
            var outer = new EllipseGeometry(new Rect(orb.X - 11, orb.Y - 11, 22, 22));
            var inner = new EllipseGeometry(new Rect(orb.X - 4, orb.Y - 14, 19, 19));
            context.DrawGeometry(new SolidColorBrush(Color.Parse("#f4eedb")), null, new CombinedGeometry(GeometryCombineMode.Exclude, outer, inner));
        }
        else context.DrawEllipse(new SolidColorBrush(Color.Parse("#fff3cd")), null, orb, 13, 13);
        using (context.PushTransform(Matrix.CreateScale(rect.Width / 1200, rect.Height / 300)))
        {
            void Shape(string path, string color, double opacity = 1) { using (context.PushOpacity(opacity)) context.DrawGeometry(new SolidColorBrush(Color.Parse(color)), null, Path(path)); }
            Shape("M0 300Q134 244 235 220C390 183 418 126 560 149S710 77 883 130S1093 103 1360 92V340H0Z", far, .64);
            Shape("M0 322C245 284 282 178 428 185S600 137 742 122S968 184 1098 126T1360 110V340H0Z", mid, .67);
            Shape("M60 315Q274 223 426 215T659 126Q798 92 941 144L1400 168V360H60Z", near, .66);
            Shape("M0 338C138 312 198 298 305 246S456 180 544 163S666 86 775 97C838 102 889 151 981 129Q998 125 1008 140Q1033 201 1081 132C1140 126 1218 88 1400 118V380H0Z", clay);
            Shape("M248 343Q414 223 630 214C710 211 716 108 826 136S899 131 1013 143L883 326Z", earth, .45);
            Shape("M1007 130C1000 150 965 166 928 166C870 166 839 149 802 172C767 194 755 251 800 277C843 302 957 295 1004 274C1060 249 1059 153 1097 136Q1050 117 1007 130Z", shade);
            Shape("M808 274Q887 259 985 270Q940 298 835 283Z", clay, .44);
            Shape("M1006 137C993 177 904 148 841 170S760 264 811 282C753 265 744 221 787 179S942 182 1006 137", shade, .76);
            // Same transparent animal layer and placement as HabitatPanorama.vue.
            var pangolin = LoadPangolin(phase);
            var breathe = Motion ? Math.Sin(_elapsed * .95) * .45 : 0;
            context.DrawImage(pangolin, new Rect(0, 0, pangolin.PixelSize.Width, pangolin.PixelSize.Height), new Rect(767, 65 + breathe, 330, 242.65));
            Shape("M749 103Q742 77 756 58Q765 86 749 103M748 96Q724 90 727 70Q752 74 748 96M1103 134Q1102 105 1123 90Q1128 119 1103 134", phase == "night" ? "#38455e" : "#819367");
        }
        var ground = (Application.Current?.Resources["Ground"] as ISolidColorBrush)?.Color ?? Color.Parse("#f3f7fb");
        var wash = new LinearGradientBrush { StartPoint = new RelativePoint(0, .5, RelativeUnit.Relative), EndPoint = new RelativePoint(1, .5, RelativeUnit.Relative), GradientStops = [new GradientStop(ground, 0), new GradientStop(Color.FromArgb(238, ground.R, ground.G, ground.B), .37), new GradientStop(Color.FromArgb(60, ground.R, ground.G, ground.B), .75), new GradientStop(Colors.Transparent, 1)] };
        context.FillRectangle(wash, rect);
    }

    private static Bitmap LoadPangolin(string phase)
    {
        if (Pangolins.TryGetValue(phase, out var bitmap)) return bitmap;
        using var stream = AssetLoader.Open(new Uri($"avares://Qalum.Desktop/Assets/burrow/{phase}-pangolin.png"));
        return Pangolins[phase] = new Bitmap(stream);
    }

    private static Geometry Path(string data)
    {
        if (Paths.TryGetValue(data, out var geometry)) return geometry;
        return Paths[data] = Geometry.Parse(data);
    }
}
