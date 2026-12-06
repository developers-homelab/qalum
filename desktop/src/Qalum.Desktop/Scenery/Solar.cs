namespace Qalum.Desktop.Scenery;

/// <summary>Geographic point in decimal degrees (north/east positive).</summary>
public readonly record struct GeoPoint(double Latitude, double Longitude);

/// <summary>
/// Port of web/console/src/solar.ts: NOAA's general solar position equations
/// (gml.noaa.gov/grad/solcalc/solareqns.PDF). Pure functions: no clock, storage
/// or network.
/// </summary>
public static class Solar
{
    /// <summary>Degrees below and above the horizon that bound dawn and dusk (civil twilight).</summary>
    public const double Twilight = 6;

    private const double Rad = Math.PI / 180;
    private const double Day = 86_400_000;

    private static double Wrap(double degrees) => ((degrees % 360) + 540) % 360 - 180;

    private static double UtcYearStart(int year) => new DateTimeOffset(year, 1, 1, 0, 0, 0, TimeSpan.Zero).ToUnixTimeMilliseconds();

    /// <summary>Equation of time in minutes and declination in radians; the year fraction counts from 00:00 UTC on 1 January.</summary>
    private static (double Eqtime, double Decl) Terms(double timeMs)
    {
        var year = DateTimeOffset.FromUnixTimeMilliseconds((long)Math.Floor(timeMs)).UtcDateTime.Year;
        var start = UtcYearStart(year);
        var g = 2 * Math.PI * ((timeMs - start) / Day) / ((UtcYearStart(year + 1) - start) / Day);
        return (
            229.18 * (0.000075 + 0.001868 * Math.Cos(g) - 0.032077 * Math.Sin(g)
                - 0.014615 * Math.Cos(2 * g) - 0.040849 * Math.Sin(2 * g)),
            0.006918 - 0.399912 * Math.Cos(g) + 0.070257 * Math.Sin(g)
                - 0.006758 * Math.Cos(2 * g) + 0.000907 * Math.Sin(2 * g)
                - 0.002697 * Math.Cos(3 * g) + 0.00148 * Math.Sin(3 * g));
    }

    /// <summary>Degrees from solar noon in [-180, 180): negative before noon, positive after.</summary>
    private static double HourAngle(double timeMs, double lon, double eqtime)
    {
        var minutes = (((timeMs % Day) + Day) % Day) / 60_000;
        return Wrap((minutes + eqtime) / 4 + lon - 180);
    }

    /// <summary>Sun elevation in degrees above the horizon, and its hour angle.</summary>
    public static (double Elevation, double HourAngle) SolarPosition(double timeMs, double lat, double lon)
    {
        var (eqtime, decl) = Terms(timeMs);
        var hour = HourAngle(timeMs, lon, eqtime);
        var phi = lat * Rad;
        var cosZenith = Math.Sin(phi) * Math.Sin(decl) + Math.Cos(phi) * Math.Cos(decl) * Math.Cos(hour * Rad);
        return (90 - Math.Acos(Math.Max(-1, Math.Min(1, cosZenith))) / Rad, hour);
    }

    /// <summary>Civil twilight phase at a geographic point, matching web/console/src/solar.ts.</summary>
    public static string SolarPhase(DateTimeOffset now, GeoPoint location)
    {
        var (elevation, hour) = SolarPosition(now.ToUnixTimeMilliseconds(), location.Latitude, location.Longitude);
        return elevation < -Twilight ? "night" : elevation >= Twilight ? "day" : hour < 0 ? "dawn" : "dusk";
    }

    /// <summary>Local clock fallback bands when no timezone coordinate is known.</summary>
    public static string ClockPhase(DateTimeOffset now)
    {
        var hour = now.Hour + now.Minute / 60d + now.Second / 3600d;
        return hour is < 5 or >= 21 ? "night" : hour < 8 ? "dawn" : hour < 17 ? "day" : "dusk";
    }

    /// <summary>Resolves a user daylight choice ("auto", "dawn", "day", "dusk", "night") into a concrete phase.</summary>
    public static string ResolvePhase(string? choice, DateTimeOffset now, GeoPoint? location) =>
        choice is "dawn" or "day" or "dusk" or "night"
            ? choice
            : location is { } point ? SolarPhase(now, point) : ClockPhase(now);
}
