using System.Text.RegularExpressions;
using Qalum.Api;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// One saved server on the Remote page (V9). The list shows its summary (name, address, state, a one-line reason);
/// the details below hold the "Remote" and "允許遠端管理連線" switches. A switch shows what the user asked for while the
/// request runs; <see cref="Sync"/> puts it back to what the daemon reports when the request is cancelled or refused.
/// </summary>
public sealed class RemoteRow : ObservableObject
{
    private readonly ServerInfo server;
    private readonly Action<RemoteRow, bool>? switchRemote, switchManage;
    private RemoteStatus? status;
    private bool remoteSwitch, manageSwitch;

    public RemoteRow(ServerInfo server, RemoteStatus? status, Action<RemoteRow, bool>? switchRemote = null, Action<RemoteRow, bool>? switchManage = null)
    {
        this.server = server; this.status = status;
        this.switchRemote = switchRemote; this.switchManage = switchManage;
        remoteSwitch = Enabled; manageSwitch = ManageConnections == true;
    }

    public string Server => server.Name;
    public string Host => server.Host;
    public bool Paired => status?.Paired == true;
    public bool Enabled => status?.Enabled == true;
    public string DeviceId => status?.DeviceId is { Length: > 0 } id ? id : "—";
    public string State => status?.State ?? "off";
    public string LastError => status?.LastError ?? "";
    public bool HasError => LastError.Length > 0;
    public string StateLabel => State switch
    {
        "connected" => T("remote.state.connected"),
        "connecting" => T("remote.state.connecting"),
        "retrying" => T("remote.state.retrying"),
        _ => Paired ? T("remote.state.off") : T("remote.state.unpaired")
    };
    public bool Connected => State == "connected";
    public bool Retrying => State is "retrying" or "connecting";
    public bool NeedsPairing => !Paired;
    /// <summary>Remote can be turned on only for a paired server; one that is on can always be turned off.</summary>
    public bool CanSwitchRemote => Paired || Enabled;
    /// <summary>The device-side remote-management switch (A3); null when the daemon does not report it.</summary>
    public bool? ManageConnections => status?.ManageConnections;
    public bool HasManageSwitch => Paired && ManageConnections is not null;
    public RemoteError? Problem => HasError ? RemoteError.Describe(LastError) : null;
    /// <summary>The one line the list shows under the state.</summary>
    public string ErrorSummary => Problem?.Summary ?? "";
    /// <summary>The details' explanation in the current language; the daemon's own words stay in <see cref="LastError"/>, under "詳細".</summary>
    public string ErrorExplanation => Problem?.Explanation ?? "";
    public string RemoteSwitchName => T("remote.switchName", Server);
    public string ManageSwitchName => T("remote.manageName", Server);
    public string PairName => T("remote.pairName", Server);

    /// <summary>The language changed: every text above is read again.</summary>
    public void Relocalize()
    {
        foreach (var name in new[] { nameof(StateLabel), nameof(ErrorSummary), nameof(ErrorExplanation), nameof(RemoteSwitchName), nameof(ManageSwitchName), nameof(PairName) })
            Changed(name);
    }

    /// <summary>The "Remote" switch. Setting it asks to turn Remote on or off; it shows the request until the answer.</summary>
    public bool RemoteSwitch
    {
        get => remoteSwitch;
        set { if (!Set(ref remoteSwitch, value)) return; if (value != Enabled) switchRemote?.Invoke(this, value); }
    }
    /// <summary>The "允許遠端管理連線" switch, as <see cref="RemoteSwitch"/>.</summary>
    public bool ManageSwitch
    {
        get => manageSwitch;
        set { if (!Set(ref manageSwitch, value)) return; if (value != (ManageConnections == true)) switchManage?.Invoke(this, value); }
    }

    /// <summary>Takes the daemon's answer to a switch, so the row is right even before the next refresh.</summary>
    public void Apply(RemoteStatus answer)
    {
        status = answer;
        foreach (var name in new[] { nameof(Paired), nameof(Enabled), nameof(DeviceId), nameof(State), nameof(LastError), nameof(HasError), nameof(StateLabel),
            nameof(Connected), nameof(Retrying), nameof(NeedsPairing), nameof(CanSwitchRemote), nameof(ManageConnections), nameof(HasManageSwitch),
            nameof(Problem), nameof(ErrorSummary), nameof(ErrorExplanation) }) Changed(name);
        Sync();
    }
    /// <summary>Puts both switches back to what the daemon last reported.</summary>
    public void Sync()
    {
        remoteSwitch = Enabled; manageSwitch = ManageConnections == true;
        Changed(nameof(RemoteSwitch)); Changed(nameof(ManageSwitch));
    }
}

/// <summary>
/// One user-config connection under the selected server: its name, target and an "允許" switch. The row knows its
/// server, so the switch changes this connection for this server even if the selection moves meanwhile.
/// </summary>
public sealed class RemotePermissionRow : ObservableObject
{
    private readonly Action<RemotePermissionRow, bool>? switchAllowed;
    private bool allowedSwitch;

    public RemotePermissionRow(string server, RemoteConnectionPermission info, Action<RemotePermissionRow, bool>? switchAllowed = null)
    {
        Server = server; Info = info; this.switchAllowed = switchAllowed;
        allowedSwitch = info.Allowed;
    }

    public string Server { get; }
    public RemoteConnectionPermission Info { get; private set; }
    public string Name => Info.Name;
    public string Target => $"{Info.ServiceProtocol ?? "http"}://{(string.IsNullOrEmpty(Info.ServiceHost) ? "localhost" : Info.ServiceHost)}:{Info.ServicePort}";
    public bool Allowed => Info.Allowed;
    /// <summary>An allowed connection can always be excluded; one the server cannot operate cannot be allowed.</summary>
    public bool CanChange => Allowed || Info.Available;
    public bool Unavailable => !Info.Available;
    public string Reason => Info.Available ? "" : Info.Reason ?? T("remote.permission.unavailable");
    public string SwitchName => T("remote.permission.switchName", Server, Name);

    /// <summary>The language changed: every text above is read again.</summary>
    public void Relocalize() { Changed(nameof(Reason)); Changed(nameof(SwitchName)); }

    public bool AllowedSwitch
    {
        get => allowedSwitch;
        set { if (!Set(ref allowedSwitch, value)) return; if (value != Allowed) switchAllowed?.Invoke(this, value); }
    }

    public void Apply(RemoteConnectionPermission answer)
    {
        Info = answer;
        foreach (var name in new[] { nameof(Info), nameof(Allowed), nameof(CanChange), nameof(Unavailable), nameof(Reason) }) Changed(name);
        Sync();
    }
    public void Sync() { allowedSwitch = Allowed; Changed(nameof(AllowedSwitch)); }
}

/// <summary>
/// A Remote channel's last error in the current language (V9). The daemon reports it in English (`last_error`); the
/// common causes are recognised from its wording -- the server refusing (HTTP status), the server unreachable, this
/// machine offline, the pairing gone -- and anything else is "無法連上 Remote". The original text is always kept for "詳細".
/// </summary>
public sealed record RemoteError(string Summary, string Explanation)
{
    public static string Fallback => T("remoteError.fallback");
    // internal/cli/daemon/remote_channel.go remoteRefusal.Error: "the server refused the Remote channel (403 forbidden): …"
    private static readonly Regex Refused = new(@"refused the Remote channel \((\d{3})", RegexOptions.CultureInvariant);
    private static readonly string[] Unpaired = ["is not paired with", "not_paired"];
    // Go's net errors, as Windows (connectex, WSA messages) and Unix word them.
    private static readonly string[] Offline = ["network is unreachable", "unreachable network", "no such host", "temporary failure in name resolution", "server misbehaving"];
    private static readonly string[] Unreachable = ["connection refused", "actively refused", "no connection could be made", "i/o timeout", "deadline exceeded",
        "did not properly respond", "connection reset", "forcibly closed", "no route to host", "host is down", "tls handshake timeout", "the remote channel closed"];

    public static RemoteError Describe(string lastError)
    {
        var text = lastError.ToLowerInvariant();
        if (text.Contains("revoked this pairing"))
            return new(T("remoteError.revoked"), T("remoteError.revokedHelp"));
        if (Unpaired.Any(text.Contains))
            return new(T("remoteError.unpaired"), T("remoteError.unpairedHelp"));
        if (Refused.Match(lastError) is { Success: true } refused)
        {
            var code = int.Parse(refused.Groups[1].Value, System.Globalization.CultureInfo.InvariantCulture);
            return code switch
            {
                401 or 403 => new(T("remoteError.refused", code), T("remoteError.forbiddenHelp", code)),
                >= 500 => new(T("remoteError.serverError", code), T("remoteError.serverErrorHelp", code)),
                _ => new(T("remoteError.refused", code), T("remoteError.refusedHelp", code))
            };
        }
        if (Offline.Any(text.Contains))
            return new(T("remoteError.offline"), T("remoteError.offlineHelp"));
        // A bare io.EOF ("…: EOF") is the connection closing under the channel; "unexpected EOF" in a message is not.
        if (Unreachable.Any(text.Contains) || lastError == "EOF" || lastError.EndsWith(": EOF", StringComparison.Ordinal))
            return new(T("remoteError.unreachable"), T("remoteError.unreachableHelp"));
        return new(Fallback, T("remoteError.fallbackHelp"));
    }
}
