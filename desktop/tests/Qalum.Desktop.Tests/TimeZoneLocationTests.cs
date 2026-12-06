using Qalum.Desktop.Scenery;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>The scenery's place is guessed from the time zone as the console guesses it (V1).</summary>
public sealed class TimeZoneLocationTests
{
    private static readonly IReadOnlyDictionary<string, GeoPoint> Points = TimeZoneLocation.Points;

    // Standard offsets in minutes for the injected zones (east positive, as the console's standardOffset).
    private static readonly Dictionary<string, int> Offsets = new()
    {
        ["Asia/Taipei"] = 480, ["Asia/Shanghai"] = 480, ["Asia/Hong_Kong"] = 480,
        ["America/Los_Angeles"] = -480, ["America/Metlakatla"] = -540, ["America/New_York"] = -300,
        ["America/Chicago"] = -360, ["America/Indiana/Knox"] = -360, ["Australia/Sydney"] = 600,
    };

    private static readonly Dictionary<string, string[]> Regions = new()
    {
        ["TW"] = ["Asia/Taipei"],
        ["CN"] = ["Asia/Shanghai", "Asia/Urumqi"],
        ["US"] = ["America/Los_Angeles", "America/Metlakatla", "America/New_York", "America/Chicago", "America/Indiana/Knox"],
        ["AU"] = ["Australia/Sydney"],
    };

    private static GeoPoint? Locate(string? zone, params string[] regions) =>
        TimeZoneLocation.Locate(zone, regions, region => Regions.GetValueOrDefault(region),
            name => Offsets.TryGetValue(name, out var offset) ? offset : null, Points);

    [Fact]
    public void EmbeddedTableIsTheConsoleFile()
    {
        var directory = new DirectoryInfo(AppContext.BaseDirectory);
        while (directory is not null && !File.Exists(Path.Combine(directory.FullName, "web", "console", "src", "timezone-points.json")))
            directory = directory.Parent;
        Assert.NotNull(directory);
        using var source = File.OpenRead(Path.Combine(directory.FullName, "web", "console", "src", "timezone-points.json"));
        var expected = TimeZoneLocation.ParsePoints(source);
        Assert.Equal(expected.Count, Points.Count);
        Assert.All(expected, entry => Assert.Equal(entry.Value, Points[entry.Key]));
        Assert.Equal(new GeoPoint(25.05, 121.5), Points["Asia/Taipei"]);
        Assert.Equal(new GeoPoint(0, 120), Points["Etc/GMT-8"]);
    }

    [Fact]
    public void ANamedZoneUsesItsTablePoint()
    {
        Assert.Equal(new GeoPoint(25.05, 121.5), Locate("Asia/Taipei", "US"));
        Assert.Equal(new GeoPoint(51.5083, -0.1253), Locate("Europe/London"));
        Assert.Equal(new GeoPoint(0, 0), Locate("Etc/GMT"));
    }

    [Theory]
    [InlineData("Etc/GMT-8", true)]
    [InlineData("Etc/GMT+12", true)]
    [InlineData("Etc/GMT-14", true)]
    [InlineData("Etc/GMT+0", false)]
    [InlineData("Etc/GMT-0", false)]
    [InlineData("Etc/GMT", false)]
    [InlineData("Etc/GMT+100", false)]
    [InlineData("Asia/Taipei", false)]
    public void OnlyANonzeroEtcGmtIsAFixedOffset(string zone, bool expected) => Assert.Equal(expected, TimeZoneLocation.IsFixedOffset(zone));

    [Fact]
    public void AFixedOffsetUsesTheRegionsOnlyZoneAtThatStandardOffset()
    {
        Assert.Equal(new GeoPoint(25.05, 121.5), Locate("Etc/GMT-8", "TW"));
        // POSIX sign: Etc/GMT+8 is UTC−8; Metlakatla (UTC−9) is not a match.
        Assert.Equal(Points["America/Los_Angeles"], Locate("Etc/GMT+8", "US"));
    }

    [Fact]
    public void SeveralMatchesAreNoGuessAndFallToTheOffsetsEquatorialPoint()
    {
        // Chicago and Indiana/Knox share UTC−6: the console makes no guess, and Etc/GMT+6 is (0, −90) in the table.
        Assert.Null(TimeZoneLocation.InferTimeZone("Etc/GMT+6", ["US"], region => Regions.GetValueOrDefault(region),
            name => Offsets.TryGetValue(name, out var offset) ? offset : null, Points));
        Assert.Equal(new GeoPoint(0, -90), Locate("Etc/GMT+6", "US", "TW"));
    }

    [Fact]
    public void ARegionWithoutAMatchPassesToTheNextRegionOnce()
    {
        Assert.Equal(new GeoPoint(25.05, 121.5), Locate("Etc/GMT-8", "US", "US", "TW"));
        Assert.Equal(new GeoPoint(0, 120), Locate("Etc/GMT-8", "US", "AU"));
    }

    [Fact]
    public void AnUnavailableRegionSourceIsNoGuess()
    {
        Assert.Equal(new GeoPoint(0, 120), TimeZoneLocation.Locate("Etc/GMT-8", ["TW"], _ => null, _ => 480, Points));
        Assert.Equal(new GeoPoint(0, 120), TimeZoneLocation.Locate("Etc/GMT-8", ["TW"], _ => throw new InvalidOperationException(), _ => 480, Points));
        Assert.Equal(new GeoPoint(0, 120), TimeZoneLocation.Locate("Etc/GMT-8", [], _ => ["Asia/Taipei"], _ => 480, Points));
        Assert.Equal(new GeoPoint(0, 120), TimeZoneLocation.Locate("Etc/GMT-8", ["TW"], _ => ["Asia/Taipei"], _ => null, Points));
    }

    [Fact]
    public void WithoutATablePointThereIsNoPlace()
    {
        // As the console's timezonePosition: no point, no place. Solar.ResolvePhase
        // then falls back to local clock bands.
        Assert.Null(Locate("Mars/Olympus_Mons"));
        Assert.Null(Locate(null));
        Assert.Null(Locate(""));
        var phase = Solar.ResolvePhase("auto", new DateTimeOffset(2026, 11, 28, 9, 0, 0, TimeSpan.FromHours(5.75)),
            Locate("Mars/Olympus_Mons"));
        Assert.Equal("day", phase);
    }

    [Fact]
    public void ZoneTabRowsAreReadByCountry()
    {
        string[] lines = ["# comment", "TW\t+2503+12130\tAsia/Taipei", "US\t+340308-1181434\tAmerica/Los_Angeles\tPacific", "us\t+404251-0740023\tAmerica/New_York", "bad line"];
        Assert.Equal(["Asia/Taipei"], SystemTimeZoneLocation.ParseZoneTab(lines, "TW"));
        Assert.Equal(["America/Los_Angeles", "America/New_York"], SystemTimeZoneLocation.ParseZoneTab(lines, "US"));
        Assert.Empty(SystemTimeZoneLocation.ParseZoneTab(lines, "JP"));
    }

    [Fact]
    public void TheOperatingSystemSourcesAnswerForKnownRegionsAndZones()
    {
        var taiwan = SystemTimeZoneLocation.ZonesInRegion("TW");
        if (!OperatingSystem.IsWindows() && !File.Exists("/usr/share/zoneinfo/zone.tab"))
        {
            Assert.Null(taiwan);
            return;
        }
        Assert.Equal(["Asia/Taipei"], taiwan);
        var us = SystemTimeZoneLocation.ZonesInRegion("US");
        Assert.NotNull(us);
        Assert.Contains("America/Los_Angeles", us);
        Assert.Contains("America/New_York", us);
        Assert.Empty(SystemTimeZoneLocation.ZonesInRegion("ZZ") ?? []);
        Assert.Equal(480, SystemTimeZoneLocation.StandardOffsetMinutes("Asia/Taipei", 2026));
        Assert.Equal(-480, SystemTimeZoneLocation.StandardOffsetMinutes("America/Los_Angeles", 2026));
        Assert.Null(SystemTimeZoneLocation.StandardOffsetMinutes("Mars/Olympus_Mons", 2026));
        if (OperatingSystem.IsWindows())
        {
            Assert.Equal("Asia/Taipei", SystemTimeZoneLocation.IanaId("Taipei Standard Time", "TW"));
            Assert.Equal("Asia/Hong_Kong", SystemTimeZoneLocation.IanaId("China Standard Time", "HK"));
            Assert.Equal("Etc/GMT+8", SystemTimeZoneLocation.IanaId("UTC-08", "US"));
        }
        else Assert.Equal("Asia/Taipei", SystemTimeZoneLocation.IanaId("Asia/Taipei", "TW"));
    }
}
