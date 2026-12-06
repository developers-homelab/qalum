using System.Globalization;
using System.Runtime.InteropServices;

namespace Qalum.Desktop.Scenery;

/// <summary>
/// Reads the operating system's time zone and country/region for
/// <see cref="TimeZoneLocation.Locate"/>. No device location, no network.
/// </summary>
public static class SystemTimeZoneLocation
{
    public static GeoPoint? Locate(DateTimeOffset now)
    {
        var local = TimeZoneInfo.Local;
        var region = CurrentRegion();
        string[] regions = region is null ? [] : [region];
        return TimeZoneLocation.Locate(IanaId(local.Id, region), regions, ZonesInRegion,
            zone => StandardOffsetMinutes(zone, now.UtcDateTime.Year), TimeZoneLocation.Points);
    }

    /// <summary>Two-letter ISO region of the operating system's country/region setting, or null.</summary>
    public static string? CurrentRegion()
    {
        try
        {
            var name = RegionInfo.CurrentRegion.TwoLetterISORegionName;
            return name.Length == 2 && name.All(char.IsAsciiLetterUpper) ? name : null;
        }
        catch (Exception error) when (error is ArgumentException or InvalidOperationException) { return null; }
    }

    /// <summary>
    /// Windows reports a Windows zone ID: convert it with CLDR's windowsZones mapping for the
    /// region (ICU's own host detection, which browsers use, passes the region the same way);
    /// other platforms already report an IANA name.
    /// </summary>
    public static string? IanaId(string id, string? region)
    {
        if (!OperatingSystem.IsWindows()) return id;
        return TimeZoneInfo.TryConvertWindowsIdToIanaId(id, region, out var iana) ? iana : null;
    }

    /// <summary>Lower of the January and July UTC offsets of a zone in a year, as the console's standardOffset.</summary>
    public static int? StandardOffsetMinutes(string zone, int year)
    {
        try
        {
            var info = TimeZoneInfo.FindSystemTimeZoneById(zone);
            var january = info.GetUtcOffset(new DateTime(year, 1, 1, 0, 0, 0, DateTimeKind.Utc));
            var july = info.GetUtcOffset(new DateTime(year, 7, 1, 0, 0, 0, DateTimeKind.Utc));
            return (int)Math.Min(january.TotalMinutes, july.TotalMinutes);
        }
        catch (Exception error) when (error is TimeZoneNotFoundException or InvalidTimeZoneException) { return null; }
    }

    /// <summary>
    /// Canonical IANA zones located in a region. Windows: the system ICU (icu.dll,
    /// ucal_openTimeZoneIDEnumeration with UCAL_ZONE_TYPE_CANONICAL_LOCATION, the call
    /// behind the browser's Intl.Locale getTimeZones). Elsewhere: tzdata's zone.tab.
    /// Null when the source is unavailable, which means no guess.
    /// </summary>
    public static IReadOnlyList<string>? ZonesInRegion(string region)
    {
        if (OperatingSystem.IsWindows()) return IcuZones(region);
        try { return ParseZoneTab(File.ReadLines("/usr/share/zoneinfo/zone.tab"), region); }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException) { return null; }
    }

    /// <summary>zone.tab rows are "country-code TAB coordinates TAB zone [TAB comment]"; '#' starts a comment.</summary>
    public static IReadOnlyList<string> ParseZoneTab(IEnumerable<string> lines, string region) =>
        lines.Where(line => line.Length > 0 && line[0] != '#')
            .Select(line => line.Split('\t'))
            .Where(fields => fields.Length >= 3 && string.Equals(fields[0], region, StringComparison.OrdinalIgnoreCase))
            .Select(fields => fields[2].Trim())
            .ToList();

    private const int CanonicalLocation = 2; // UCAL_ZONE_TYPE_CANONICAL_LOCATION

    private static IReadOnlyList<string>? IcuZones(string region)
    {
        try
        {
            var status = 0;
            var enumeration = ucal_openTimeZoneIDEnumeration(CanonicalLocation, region, IntPtr.Zero, ref status);
            if (enumeration == IntPtr.Zero || status > 0) return null;
            try
            {
                var zones = new List<string>();
                while (true)
                {
                    var item = uenum_next(enumeration, out var length, ref status);
                    if (status > 0) return null;
                    if (item == IntPtr.Zero) break;
                    zones.Add(Marshal.PtrToStringAnsi(item, length));
                }
                return zones;
            }
            finally { uenum_close(enumeration); }
        }
        catch (Exception error) when (error is DllNotFoundException or EntryPointNotFoundException or BadImageFormatException) { return null; }
    }

    [DllImport("icu.dll", CallingConvention = CallingConvention.Cdecl, ExactSpelling = true)]
    private static extern IntPtr ucal_openTimeZoneIDEnumeration(int zoneType, [MarshalAs(UnmanagedType.LPStr)] string region, IntPtr rawOffset, ref int status);

    [DllImport("icu.dll", CallingConvention = CallingConvention.Cdecl, ExactSpelling = true)]
    private static extern IntPtr uenum_next(IntPtr enumeration, out int length, ref int status);

    [DllImport("icu.dll", CallingConvention = CallingConvention.Cdecl, ExactSpelling = true)]
    private static extern void uenum_close(IntPtr enumeration);
}
