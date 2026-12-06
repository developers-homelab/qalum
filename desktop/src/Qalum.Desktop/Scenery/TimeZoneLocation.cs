using System.Text.Json;
using System.Text.RegularExpressions;

namespace Qalum.Desktop.Scenery;

/// <summary>
/// Where the scenery stands, guessed from the time zone the same way the console does
/// (web/console/src/timezone.ts and inferTimeZone in public/appearance-init.js). Pure:
/// the zone, regions and offsets are parameters; <see cref="SystemTimeZoneLocation"/>
/// reads them from the operating system.
/// </summary>
public static partial class TimeZoneLocation
{
    /// <summary>The console's generated table (web/console/src/timezone-points.json), embedded by link, not copied.</summary>
    public static IReadOnlyDictionary<string, GeoPoint> Points => EmbeddedPoints.Value;

    private static readonly Lazy<IReadOnlyDictionary<string, GeoPoint>> EmbeddedPoints = new(() =>
    {
        using var stream = typeof(TimeZoneLocation).Assembly.GetManifestResourceStream("Qalum.Desktop.timezone-points.json")
            ?? throw new InvalidOperationException("The embedded timezone-points.json resource is missing.");
        return ParsePoints(stream);
    });

    public static IReadOnlyDictionary<string, GeoPoint> ParsePoints(Stream json)
    {
        var raw = JsonSerializer.Deserialize<Dictionary<string, double[]>>(json) ?? [];
        return raw.Where(entry => entry.Value.Length == 2)
            .ToDictionary(entry => entry.Key, entry => new GeoPoint(entry.Value[0], entry.Value[1]), StringComparer.Ordinal);
    }

    [GeneratedRegex(@"^Etc/GMT([+-])([1-9]\d?)$")]
    private static partial Regex FixedOffsetPattern();

    /// <summary>A nonzero <c>Etc/GMT±N</c> names an offset, not a place.</summary>
    public static bool IsFixedOffset(string zone) => FixedOffsetPattern().IsMatch(zone);

    /// <summary>
    /// For a fixed offset, the one zone of the first region that has zones in the table at
    /// that standard offset; several matches mean no guess. Mirrors the console's
    /// inferTimeZone, with the operating system's regions in place of the browser languages'.
    /// </summary>
    /// <param name="zonesInRegion">Canonical IANA zones of a region, or null when unknown.</param>
    /// <param name="standardOffsetMinutes">The lower of a zone's January and July UTC offsets, or null when unknown.</param>
    public static string? InferTimeZone(string zone, IEnumerable<string> regions, Func<string, IEnumerable<string>?> zonesInRegion,
        Func<string, int?> standardOffsetMinutes, IReadOnlyDictionary<string, GeoPoint> points)
    {
        var match = FixedOffsetPattern().Match(zone);
        if (!match.Success) return null;
        // POSIX sign: Etc/GMT-8 is eight hours east of UTC.
        var offset = (match.Groups[1].Value == "-" ? 60 : -60) * int.Parse(match.Groups[2].Value, System.Globalization.CultureInfo.InvariantCulture);
        var seen = new HashSet<string>(StringComparer.Ordinal);
        foreach (var region in regions)
        {
            if (string.IsNullOrEmpty(region) || !seen.Add(region)) continue;
            try
            {
                var zones = zonesInRegion(region);
                if (zones is null) continue;
                var matches = zones.Where(name => points.ContainsKey(name) && standardOffsetMinutes(name) == offset).ToList();
                if (matches.Count > 0) return matches.Count == 1 ? matches[0] : null;
            }
            catch (Exception error) when (error is not OutOfMemoryException)
            {
                // An unknown region or an unavailable data source is no guess.
            }
        }
        return null;
    }

    /// <summary>
    /// The place for the scenery: the table point of the zone (or of the zone inferred for a
    /// fixed offset), as the console's timezonePosition. Null when the table has no point:
    /// the scenery then shows the illustrative sun and puts only the moon at the local
    /// offset's equatorial point, as the console's skyAt does.
    /// </summary>
    public static GeoPoint? Locate(string? zone, IEnumerable<string> regions, Func<string, IEnumerable<string>?> zonesInRegion,
        Func<string, int?> standardOffsetMinutes, IReadOnlyDictionary<string, GeoPoint> points)
    {
        if (!string.IsNullOrEmpty(zone))
        {
            var name = InferTimeZone(zone, regions, zonesInRegion, standardOffsetMinutes, points) ?? zone;
            if (points.TryGetValue(name, out var point)) return point;
        }
        return null;
    }
}
