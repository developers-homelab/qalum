using Avalonia.Media;

namespace Qalum.Desktop.Scenery;

/// <summary>Console lighting.ts keyframes: cool predawn and warm sunset follow separate ramps.</summary>
public readonly record struct HabitatLight(string Sky, string Haze, string Far, string Mid, string Near, string Clay, string Earth, string Sand, string Shade)
{
    private static readonly (int Minute, Color[] Colors)[] Stops =
    [
        Stop(0, "09132d 2f4675 324675 293865 1b3050 473d55 30283d 746078 17172b"),
        Stop(300, "122957 878bbd 6374a2 405582 253e66 504e72 373d63 818bb5 1a2240"),
        Stop(350, "699bce ffe0c3 c3becf 929fbe 647dab 977c89 6a5776 efc6b5 342a45"),
        Stop(420, "9ccbef fff8db c2d7df 97c1cf 73a5b6 ae7b5f 865347 e9c087 412b2b"),
        Stop(720, "71b7eb ebf9ff b2d7ea 90bfd7 6ea7bf ae7354 88553e e7b578 412919"),
        Stop(1020, "b097c0 ffd37b db9482 b37e88 8a6988 c76b42 944535 ffba57 421f28"),
        Stop(1080, "684583 ffaa51 ba5d6d 864969 5f3b65 9e4141 68283d f97739 2c162e"),
        Stop(1140, "242255 9d516e 624576 43305d 30254e 603652 42233f b45469 20172c"),
        Stop(1260, "101b3b 414a72 3a4470 2b3661 1d2c4d 493c54 33283d 775e78 1a162c"),
        Stop(1440, "09132d 2f4675 324675 293865 1b3050 473d55 30283d 746078 17172b")
    ];

    private static (int, Color[]) Stop(int minute, string colors) => (minute, colors.Split(' ').Select(value => Color.Parse("#" + value)).ToArray());

    public static HabitatLight At(string phase, double progress)
    {
        var (start, end) = phase switch { "dawn" => (300, 420), "dusk" => (1020, 1140), "night" => (1140, 1740), _ => (420, 1020) };
        var minute = (start + (end - start) * Math.Clamp(progress, 0, 1)) % 1440;
        var index = Array.FindIndex(Stops, stop => stop.Minute >= minute);
        index = Math.Max(1, index);
        var before = Stops[index - 1]; var after = Stops[index];
        var amount = (minute - before.Minute) / (after.Minute - before.Minute);
        string Mix(int field)
        {
            var a = before.Colors[field]; var b = after.Colors[field];
            byte Channel(byte x, byte y) => (byte)Math.Round(x + (y - x) * amount);
            return Color.FromRgb(Channel(a.R, b.R), Channel(a.G, b.G), Channel(a.B, b.B)).ToString();
        }
        return new(Mix(0), Mix(1), Mix(2), Mix(3), Mix(4), Mix(5), Mix(6), Mix(7), Mix(8));
    }
}
