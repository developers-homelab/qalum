using System.Text;
using System.Xml.Linq;

namespace Qalum.Desktop.Services;

/// <summary>Pure registration builders, separately testable without modifying OS settings.</summary>
public static class AutoStartRegistration
{
    public const string Name = "QalumDesktop";
    public const string MacLabel = "net.qalum.desktop";

    public static string WindowsCommand(string executablePath)
    {
        ValidateExecutablePath(executablePath);
        if (executablePath.Contains('"')) throw new ArgumentException("Executable path cannot contain a quote.", nameof(executablePath));
        return $"\"{executablePath}\" --minimized";
    }

    public static string MacLaunchAgent(string executablePath)
    {
        ValidateExecutablePath(executablePath);
        return new XDocument(
            new XDeclaration("1.0", "UTF-8", null),
            new XDocumentType("plist", "-//Apple//DTD PLIST 1.0//EN", "http://www.apple.com/DTDs/PropertyList-1.0.dtd", null),
            new XElement("plist", new XAttribute("version", "1.0"), new XElement("dict",
                new XElement("key", "Label"), new XElement("string", MacLabel),
                new XElement("key", "ProgramArguments"), new XElement("array",
                    new XElement("string", executablePath), new XElement("string", "--minimized")),
                new XElement("key", "RunAtLoad"), new XElement("true"),
                new XElement("key", "ProcessType"), new XElement("string", "Interactive"))))
            .ToString();
    }

    public static string LinuxDesktopEntry(string executablePath)
    {
        ValidateExecutablePath(executablePath);
        if (executablePath.Contains('=')) throw new ArgumentException("Desktop entry executable paths cannot contain '='.", nameof(executablePath));
        var escaped = new StringBuilder();
        foreach (var character in executablePath)
        {
            // Desktop values are unescaped first, then Exec arguments; these are two escaping layers.
            escaped.Append(character switch
            {
                '\\' => "\\\\\\\\",
                '"' => "\\\\\"",
                '`' => "\\\\`",
                '$' => "\\\\$",
                '%' => "%%",
                _ => character.ToString()
            });
        }
        return $"[Desktop Entry]\nType=Application\nVersion=1.0\nName=Qalum Desktop\nComment=Manage Qalum tunnels\nExec=\"{escaped}\" --minimized\nTerminal=false\nStartupNotify=false\nX-GNOME-Autostart-enabled=true\n";
    }

    private static void ValidateExecutablePath(string executablePath)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(executablePath);
        if (executablePath.Any(char.IsControl) || !Path.IsPathFullyQualified(executablePath))
            throw new ArgumentException("An absolute executable path without control characters is required.", nameof(executablePath));
    }
}
