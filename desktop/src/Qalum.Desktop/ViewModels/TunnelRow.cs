using System.Globalization;
using Qalum.Api;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>One tunnel. Its texts are in the language current when the row was made; a language change makes new rows.</summary>
public sealed class TunnelRow(TunnelInfo info)
{
    public TunnelInfo Info { get; } = info;
    public string Name => Info.Name;
    /// <summary>The stack the tunnel belongs to (<c>TunnelInfo.stack</c>; never taken from the name, ST-030).</summary>
    public string? Stack => string.IsNullOrEmpty(Info.Stack) ? null : Info.Stack;
    /// <summary>The list's name: a stack's tunnel shows the file's short connection name, others their own.</summary>
    public string DisplayName => Stack is not null && !string.IsNullOrEmpty(Info.StackConnection) ? Info.StackConnection : Name;
    /// <summary>The full tunnel name, for the tip (a stack's tunnel is named <c>&lt;stack&gt;-&lt;connection&gt;</c> in the daemon).</summary>
    public string NameTip => Stack is null ? Name : T("tunnels.stackTunnelTip", Name, Stack);
    /// <summary>The first row of a stack's group carries the group's heading.</summary>
    public bool StartsGroup { get; init; }
    public string GroupHeading => Stack is null ? "" : T("tunnels.stackGroup", Stack);
    public string Server => Info.Server;
    public string State => Info.State;
    public bool Connected => State == "connected";
    public bool Failed => State == "failed";
    public bool Retrying => State is "connecting" or "reconnecting";
    public string Public => string.IsNullOrEmpty(Info.Public) ? T("tunnel.noPublic") : Info.Public;
    public string Local => Info.Waiting == true ? T("tunnel.waitingLocal") : $"{(string.IsNullOrEmpty(Info.LocalHost) ? "localhost" : Info.LocalHost)}:{Info.Local}";
    public string Route => $"{Local}   →   {Server}";
    public string Requests => Info.Requests.ToString("N0", CultureInfo.InvariantCulture);
    public string StateLabel => State switch
    {
        "connected" => T("tunnel.state.connected"),
        "connecting" => T("tunnel.state.connecting"),
        "reconnecting" => T("tunnel.state.reconnecting"),
        "failed" => T("tunnel.state.failed"),
        "stopped" => T("tunnel.state.stopped"),
        _ => State
    };
    public string StateColor => State switch { "connected" => "#79D9AE", "failed" => "#FF9296", "stopped" => "#94A3B8", _ => "#F5C779" };
    public string Reason => State == "reconnecting"
        ? T("tunnel.retrying", Info.Attempt ?? 0, (Info.NextInMs.GetValueOrDefault() / 1000.0).ToString("0.#", CultureInfo.InvariantCulture), Info.Reason)
        : Info.Reason ?? "";
    public bool HasReason => Reason.Length > 0;
    public string Origin => Info.Origin == "remote" ? T("tunnel.origin.remote") : T("tunnel.origin.local");
    public string Requested => string.IsNullOrEmpty(Info.Requested) ? "—" : Info.Requested;
    public string Allocated => string.IsNullOrEmpty(Info.Allocated) ? "—" : Info.Allocated;
    public string Inspection => Info.Inspect ? T("tunnel.inspecting") : T("tunnel.notInspecting");
    /// <summary>The details line: where it was opened, the prefix asked for and given, the requests and whether they are recorded.</summary>
    public string Detail => T("tunnel.detail", Origin, Requested, Allocated, Requests, Inspection);
    public bool CanDisconnect => State is "connected" or "connecting" or "reconnecting";
}
