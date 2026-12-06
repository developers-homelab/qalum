using Qalum.Api;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// One saved server and the device key this machine holds for it. What the row offers follows the
/// key's state (none, pending, approved, invalid): one main action, and the rest in its "⋯" menu.
/// Its texts are in the language current when the row was made; a language change makes new rows.
/// </summary>
public sealed class CredentialRow(CredentialInfo info, bool current = false)
{
    public CredentialInfo Info { get; } = info;
    public string Server => Info.Server;
    public string Host => Info.Host;
    public string State => Info.State;
    public string StateLabel => State switch
    {
        "approved" => T("credential.state.approved"),
        "pending" => T("credential.state.pending"),
        "invalid" => T("credential.state.invalid"),
        _ => T("credential.state.none")
    };
    public string Account => Info.Account?.DisplayName ?? Info.Account?.Name ?? Info.Account?.Id ?? "—";
    public bool HasAccount => Info.Account is not null;
    /// <summary>The row's status line: the state, and for an approved key the account it acts for.</summary>
    public string StatusLine => State == "approved" && HasAccount ? $"{StateLabel} · {Account}" : StateLabel;
    public bool IsApproved => State == "approved";
    public bool IsInvalid => State == "invalid";
    public string KindLabel => Info.Kind switch { "device_key" => T("credential.kind.deviceKey"), null or "" => "—", var kind => kind };
    public string KeyId => Info.KeyId ?? "—";
    public string Fingerprint => Info.Fingerprint ?? "—";
    public string Problem => Info.Problem ?? "";
    public bool HasProblem => Problem.Length > 0;
    public bool Stored => Info.Stored;
    public bool Current { get; } = current;
    public string CurrentLabel => Current ? T("credential.default") : "";
    public ServerInfo ServerEntry => new() { Name = Server, Host = Host, DeviceKey = State };

    /// <summary>The one action shown on the row: log in, log in again, or none for an approved key.</summary>
    public string PrimaryAction => State switch { "approved" => "", "pending" or "invalid" => T("credential.loginAgain"), _ => T("credential.login") };
    public bool HasPrimaryAction => PrimaryAction.Length > 0;
    public string PrimaryActionName => T("credential.actionName", PrimaryAction, Server);
    public string MenuName => T("credential.menuName", Server);
    public bool CanChangeIdentity => IsApproved;
    public bool CanLogout => State is "pending" or "approved" or "invalid";
    public bool CanUseAsDefault => !Current;
}

/// <summary>One entry of a server row's "⋯" menu; only entries that apply to the row's state exist.</summary>
public sealed record ServerMenuItem(string Label, System.Windows.Input.ICommand Command, CredentialRow Row, bool Danger = false);
