namespace Qalum.Desktop.Services;

public interface IDesktopPlatform
{
    void OpenBrowser(string url);

    /// <summary>
    /// Shows <paramref name="file"/> in the system's file manager (Windows Explorer selects it, macOS Finder reveals it,
    /// Linux opens its directory). Never opens the file itself with its default program.
    /// </summary>
    void RevealInFileManager(string file);
    Task NotifyAsync(string title, string body, CancellationToken ct = default);
    bool GetAutoStart();
    void SetAutoStart(bool enabled);

    /// <summary>
    /// DT-070: asks the operating system to run the daemon's boot entry for the configuration directory of
    /// <paramref name="scope"/>. It returns once the request is made; the daemon then needs a moment to listen.
    /// </summary>
    Task<DaemonStartResult> StartDaemonAsync(string scope, CancellationToken ct = default);
}
