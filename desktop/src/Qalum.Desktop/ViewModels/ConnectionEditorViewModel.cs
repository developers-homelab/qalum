using Qalum.Api;
using Qalum.Desktop.Localization;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// The form behind `qalum config connection add|modify --global`. It only checks
/// what a form must (a number where a number goes); every rule about what a saved
/// connection may hold is the daemon's, which answers with the CLI's own refusal.
/// </summary>
public sealed class ConnectionEditorViewModel : ObservableObject
{
    public static readonly string[] Protocols = ["http", "https"];
    /// <summary>
    /// How the local service speaks, not the public address: whether the public URL is http or https
    /// is the server's (Edge TP-015).
    /// </summary>
    public static readonly string[] RestartPolicies = ["no", "always", "unless-stopped"];
    // The pickers' items stay the same objects when the language changes (only their labels do), so a picker
    // keeps its selection: replacing the items would clear it.
    private readonly OptionLabel[] protocolOptions = [new("connectionEditor.protocol.http"), new("connectionEditor.protocol.https")];
    private readonly OptionLabel[] restartOptions = [new("connectionEditor.restart.no"), new("connectionEditor.restart.always"), new("connectionEditor.restart.unlessStopped")];

    private string name = "", app = "", serviceHost = "", servicePort = "", serviceSni = "localhost", serviceDir = "", servicePortRange = "";
    private Message status = Message.Empty;
    private string inspectMaxEntries = "0", inspectMaxMb = "0";
    private int protocolIndex, restartIndex;
    private bool tlsVerify, detach, inspect, saving, tunnelRunning, serviceAuto;
    private string? originalName;

    /// <param name="existing">The saved connection to edit; null for a new one.</param>
    /// <param name="target">
    /// Where it is written: null for the user config (the saved connections page, `--global`), or a folder's local
    /// config or user config (`dir` and `scope`). Only a local config may hold an automatic port (CD-094).
    /// </param>
    public ConnectionEditorViewModel(Connection? existing = null, ConfigTarget? target = null)
    {
        Target = target;
        originalName = existing?.Name;
        if (existing is null) return;
        name = existing.Name; app = existing.App ?? "";
        serviceHost = existing.ServiceHost ?? "";
        serviceAuto = AllowsAuto && existing.ServiceAuto == true;
        serviceDir = existing.ServiceDir ?? ""; servicePortRange = existing.ServicePortRange ?? "";
        servicePort = existing.ServicePort > 0 ? existing.ServicePort.ToString() : "";
        protocolIndex = Math.Max(0, Array.IndexOf(Protocols, existing.ServiceProtocol ?? "http"));
        serviceSni = existing.ServiceSni is { Length: > 0 } sni ? sni : "localhost";
        tlsVerify = existing.ServiceTlsVerify == true; detach = existing.Detach == true; inspect = existing.Inspect == true;
        inspectMaxEntries = (existing.InspectMaxEntries ?? 0).ToString(); inspectMaxMb = (existing.InspectMaxMb ?? 0).ToString();
        restartIndex = Math.Max(0, Array.IndexOf(RestartPolicies, string.IsNullOrEmpty(existing.Restart) ? "no" : existing.Restart));
    }

    /// <summary>Null for a new connection; the saved name when editing one (the new name once a rename is saved).</summary>
    public string? OriginalName => originalName;
    public bool IsNew => originalName is null;
    /// <summary>Where the connection is written (see the constructor); null is the user config.</summary>
    public ConfigTarget? Target { get; }
    public bool IsLocal => Target?.Scope == ConfigTarget.LocalScope;
    /// <summary>An automatic port is offered only for a local config: the daemon refuses it in the user config (CD-094).</summary>
    public bool AllowsAuto => IsLocal;
    public string Intro => IsLocal ? T("connectionEditor.introLocal", Target!.Dir) : Target is null ? T("connectionEditor.intro") : T("connectionEditor.introGlobal");
    public string Title => IsNew ? T("connectionEditor.newTitle") : T("connectionEditor.editTitle", OriginalName);
    public string Name { get => name; set => Set(ref name, value); }
    /// <summary>
    /// A tunnel runs under the saved name (from Desktop's tunnel list). The daemon refuses to rename it
    /// (409 tunnel_running), so the name field is disabled until the tunnel stops; a new connection is unaffected.
    /// </summary>
    public bool TunnelRunning { get => tunnelRunning; set { if (Set(ref tunnelRunning, value)) { Changed(nameof(NameEditable)); Changed(nameof(RenameBlocked)); } } }
    public bool NameEditable => IsNew || !TunnelRunning;
    public bool RenameBlocked => !NameEditable;
    /// <summary>The trimmed new name when editing and the name was changed; otherwise null.</summary>
    public string? NewName => !IsNew && Name.Trim() is { Length: > 0 } trimmed && trimmed != OriginalName ? trimmed : null;
    /// <summary>The daemon renamed the connection: the form now edits it under its new name.</summary>
    public void Renamed(string newName)
    {
        originalName = newName; Name = newName;
        Changed(nameof(OriginalName)); Changed(nameof(Title));
    }
    public string App { get => app; set => Set(ref app, value); }
    public string ServiceHost { get => serviceHost; set => Set(ref serviceHost, value); }
    public string ServicePort { get => servicePort; set => Set(ref servicePort, value); }
    /// <summary>"自動 port": the server started under the root that listens now (CD-094 … CD-096), instead of a fixed port.</summary>
    public bool ServiceAuto { get => serviceAuto; set { if (Set(ref serviceAuto, value)) Changed(nameof(FixedPort)); } }
    public bool FixedPort => !ServiceAuto;
    /// <summary>Where the automatic port is looked for, relative to the root (CD-096); empty is the root.</summary>
    public string ServiceDir { get => serviceDir; set => Set(ref serviceDir, value); }
    /// <summary><c>lo-hi</c>, narrowing the automatic port (CD-096); empty is any.</summary>
    public string ServicePortRange { get => servicePortRange; set => Set(ref servicePortRange, value); }
    public int ProtocolIndex { get => protocolIndex; set { if (Set(ref protocolIndex, value)) Changed(nameof(UsesTls)); } }
    public IReadOnlyList<OptionLabel> ProtocolOptions => protocolOptions;
    /// <summary>The local service is https: only then do the TLS server name and certificate check apply.</summary>
    public bool UsesTls => ProtocolIndex == 1;
    public string ServiceSni { get => serviceSni; set => Set(ref serviceSni, value); }
    public bool TlsVerify { get => tlsVerify; set => Set(ref tlsVerify, value); }
    public bool Detach { get => detach; set => Set(ref detach, value); }
    public bool Inspect { get => inspect; set => Set(ref inspect, value); }
    public string InspectMaxEntries { get => inspectMaxEntries; set => Set(ref inspectMaxEntries, value); }
    public string InspectMaxMb { get => inspectMaxMb; set => Set(ref inspectMaxMb, value); }
    public int RestartIndex { get => restartIndex; set => Set(ref restartIndex, value); }
    public IReadOnlyList<OptionLabel> RestartOptions => restartOptions;
    /// <summary>What to fix, or why saving failed; shown in the current language.</summary>
    public string Status { get => status.ToString(); set => Say(Message.Plain(value)); }
    public void Say(Message message) { status = message; Changed(nameof(Status)); }
    public bool Saving { get => saving; set { Set(ref saving, value); Changed(nameof(CanSave)); } }
    public bool CanSave => !Saving;

    /// <summary>The language changed: the title, the status and the pickers' labels are read again (the choices stay).</summary>
    public void Relocalize()
    {
        Changed(nameof(Title)); Changed(nameof(Status)); Changed(nameof(Intro));
        foreach (var option in protocolOptions.Concat(restartOptions)) option.Refresh();
    }

    /// <summary>The request, or null with <see cref="Status"/> saying what to fix.</summary>
    public ConnectionRequest? ToRequest()
    {
        if (string.IsNullOrWhiteSpace(Name)) { Say(new("connectionEditor.needName")); return null; }
        var auto = AllowsAuto && ServiceAuto;
        var port = 0;
        if (!auto)
        {
            if (string.IsNullOrWhiteSpace(ServicePort)) { Say(new("connectionEditor.needPort")); return null; }
            if (!int.TryParse(ServicePort.Trim(), out port)) { Say(new("connectionEditor.portNumber")); return null; }
        }
        if (!int.TryParse(InspectMaxEntries.Trim(), out var entries) || !int.TryParse(InspectMaxMb.Trim(), out var mb))
        { Say(new("connectionEditor.inspectNumbers")); return null; }
        Say(Message.Empty);
        // A fixed port carries no automatic-port fields: the daemon refuses them there (CD-096), as `modify` drops them.
        return new ConnectionRequest
        {
            Name = IsNew ? Name.Trim() : OriginalName,
            App = App.Trim(),
            ServiceHost = ServiceHost.Trim(),
            ServicePort = port,
            ServiceAuto = auto ? true : null,
            ServiceDir = auto && ServiceDir.Trim() is { Length: > 0 } dir ? dir : null,
            ServicePortRange = auto && ServicePortRange.Trim() is { Length: > 0 } range ? range : null,
            ServiceProtocol = Protocols[Math.Clamp(ProtocolIndex, 0, Protocols.Length - 1)],
            ServiceSni = ServiceSni.Trim(),
            ServiceTlsVerify = TlsVerify,
            Detach = Detach,
            Inspect = Inspect,
            InspectMaxEntries = entries,
            InspectMaxMb = mb,
            Restart = RestartPolicies[Math.Clamp(RestartIndex, 0, RestartPolicies.Length - 1)]
        };
    }
}

/// <summary>A picker item whose label is a catalogue key, shown in the current language.</summary>
public sealed class OptionLabel(string key) : ObservableObject
{
    public string Label => T(key);
    public void Refresh() => Changed(nameof(Label));
    public override string ToString() => Label;
}

/// <summary>The form behind `qalum config server add|modify`: `--global` from the servers page, a folder's config from the folders page.</summary>
public sealed class ServerEditorViewModel : ObservableObject
{
    private string name = "", host = "";
    private Message status = Message.Empty;
    private bool saving, loginAfterSave;

    /// <param name="target">Where it is written: null for the user config, otherwise a folder's (see <see cref="ConfigTarget"/>).</param>
    public ServerEditorViewModel(ServerInfo? existing = null, ConfigTarget? target = null)
    {
        Target = target;
        OriginalName = existing?.Name;
        name = existing?.Name ?? ""; host = existing?.Host ?? "";
        loginAfterSave = target is null;
    }

    public string? OriginalName { get; }
    public bool IsNew => OriginalName is null;
    public ConfigTarget? Target { get; }
    /// <summary>"新增後立即登入" is offered for a new server of the user config; a folder's server logs in from its row.</summary>
    public bool OffersLogin => IsNew && Target is null;
    public bool IsLocal => Target?.Scope == ConfigTarget.LocalScope;
    public string Intro => IsLocal ? T("serverEditor.introLocal", Target!.Dir) : T("serverEditor.intro");
    public string Title => IsNew ? T("serverEditor.newTitle") : T("serverEditor.editTitle", OriginalName);
    public string Name { get => name; set => Set(ref name, value); }
    public string Host { get => host; set => Set(ref host, value); }
    /// <summary>"新增後立即登入": a new server is logged in to as soon as it is saved. On by default; not offered when editing.</summary>
    public bool LoginAfterSave { get => loginAfterSave; set => Set(ref loginAfterSave, value); }
    public string Status { get => status.ToString(); set => Say(Message.Plain(value)); }
    public void Say(Message message) { status = message; Changed(nameof(Status)); }
    public bool Saving { get => saving; set { Set(ref saving, value); Changed(nameof(CanSave)); } }
    public bool CanSave => !Saving;

    /// <summary>The language changed: the title and the status are read again.</summary>
    public void Relocalize() { Changed(nameof(Title)); Changed(nameof(Status)); Changed(nameof(Intro)); }

    public bool Validate()
    {
        if (IsNew && string.IsNullOrWhiteSpace(Name)) { Say(new("serverEditor.needName")); return false; }
        if (string.IsNullOrWhiteSpace(Host)) { Say(new("serverEditor.needHost")); return false; }
        Say(Message.Empty);
        return true;
    }
}
