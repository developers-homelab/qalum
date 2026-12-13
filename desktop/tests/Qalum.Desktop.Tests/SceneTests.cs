using Avalonia.Controls;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Qalum.Desktop.Controls;
using Qalum.Desktop.Scenery;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class SceneTests
{
    [Fact]
    public void DawnBrightensThroughCoolLightWhileDuskFadesThroughWarmLight()
    {
        static double Brightness(string color) { var c = Avalonia.Media.Color.Parse(color); return .2126 * c.R + .7152 * c.G + .0722 * c.B; }
        Assert.True(Brightness(HabitatLight.At("dawn", 0).Sky) < Brightness(HabitatLight.At("dawn", 1).Sky));
        Assert.True(Brightness(HabitatLight.At("dusk", 0).Sky) > Brightness(HabitatLight.At("dusk", 1).Sky));
        var dawn = Avalonia.Media.Color.Parse(HabitatLight.At("dawn", .5).Sky);
        var sunset = Avalonia.Media.Color.Parse(HabitatLight.At("dusk", .5).Haze);
        Assert.True(dawn.B > dawn.R);
        Assert.True(sunset.R > sunset.B);
        Assert.Equal(HabitatLight.At("night", 1), HabitatLight.At("dawn", 0));
    }

    [AvaloniaFact]
    public void SceneAnimationTracksMotionVisibilityAndVisualLifetime()
    {
        var scene = new BurrowScene { Width = 220, Height = 148, Daylight = "dusk" };
        var holder = new Border { Child = scene };
        var window = new Window { Width = 320, Height = 260, Content = holder };
        Assert.False(scene.IsAnimationRunning);
        try
        {
            window.Show();
            Assert.True(scene.IsAnimationRunning);
            scene.Motion = false;
            Assert.False(scene.IsAnimationRunning);
            scene.Motion = true;
            Assert.True(scene.IsAnimationRunning);
            holder.IsVisible = false;
            Assert.False(scene.IsAnimationRunning);
            holder.IsVisible = true;
            Assert.True(scene.IsAnimationRunning);
            scene.IsVisible = false;
            Assert.False(scene.IsAnimationRunning);
            scene.IsVisible = true;
            Assert.True(scene.IsAnimationRunning);
            holder.Child = null;
            Assert.False(scene.IsAnimationRunning);
            holder.Child = scene;
            Assert.True(scene.IsAnimationRunning);
        }
        finally { window.Close(); }
        Assert.False(scene.IsAnimationRunning);
    }

    [AvaloniaFact]
    public void LocalTimeResolvesSolarPhaseAndFixedOverridesIt()
    {
        var taipei = new GeoPoint(25.05, 121.5);
        var located = 0;
        var currentTime = new DateTimeOffset(2026, 10, 28, 20, 4, 0, TimeSpan.FromHours(8)); // night in Taipei
        var phases = new List<string>();
        var scene = new BurrowScene
        {
            Width = 220,
            Height = 148,
            Daylight = "auto",
            Locate = _ => { located++; return taipei; },
            Now = () => currentTime
        };
        scene.PhaseChanged += phases.Add;
        var window = new Window { Width = 320, Height = 260, Content = scene };
        try
        {
            window.Show();
            Draw(scene);
            Assert.True(located > 0);
            Assert.Equal("night", scene.ResolvedPhase);

            currentTime = new DateTimeOffset(2026, 10, 28, 12, 0, 0, TimeSpan.FromHours(8));
            scene.RefreshPhase();
            Assert.Equal("day", scene.ResolvedPhase);

            var before = located;
            scene.Daylight = "dusk";
            Draw(scene);
            Assert.Equal(before, located);
            Assert.Equal("dusk", scene.ResolvedPhase);
            Assert.Contains("dusk", phases);
        }
        finally { window.Close(); }
    }

    private static void Draw(BurrowScene scene)
    {
        scene.InvalidateVisual();
        Dispatcher.UIThread.RunJobs();
        AvaloniaHeadlessPlatform.ForceRenderTimerTick();
        Dispatcher.UIThread.RunJobs();
    }
}
