using Qalum.Api;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// A stack the daemon has (ST-010): one row of the stacks table, its connections under it when expanded (as Docker
/// Desktop shows a compose project). Its texts are in the language current when the row was made; a language change
/// makes new rows. Which rows are expanded and which profiles are chosen outlive the rows.
/// </summary>
public sealed class StackRow : ObservableObject
{
    private readonly ISet<string> expanded;

    public StackRow(StackInfo info, bool fileExists, ISet<string> selectedProfiles, ISet<string> expandedStacks)
    {
        Info = info;
        FileExists = fileExists;
        expanded = expandedStacks;
        Connections = info.Connections.Select(c => new StackConnectionRow(this, c)).ToArray();
        Profiles = info.Connections.SelectMany(c => c.Profiles ?? []).Distinct(StringComparer.Ordinal).Order(StringComparer.Ordinal)
            .Select(p => new ProfileOption(p, selectedProfiles)).ToArray();
    }

    public StackInfo Info { get; }
    public string Name => Info.Name;
    /// <summary>The compose file's full path, as the daemon has it recorded.</summary>
    public string File => Info.File;
    /// <summary>The file with its directory only (<c>shop\qalum-compose.yaml</c>); the full path is in the tip.</summary>
    public string ShortFile => Path.GetFileName(Info.Dir.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)) is { Length: > 0 } dir
        ? Path.Combine(dir, Path.GetFileName(Info.File)) : Info.File;
    public string Dir => Info.Dir;
    public string Error => Info.Error ?? "";
    public bool HasError => !string.IsNullOrEmpty(Info.Error);
    public IReadOnlyList<StackConnectionRow> Connections { get; }
    public IReadOnlyList<ProfileOption> Profiles { get; }
    public bool HasProfiles => Profiles.Count > 0;
    /// <summary>"在檔案總管中顯示" is offered only for a file that is there; never opens the file itself.</summary>
    public bool FileExists { get; }
    public string RevealHelp => FileExists ? T("stacks.revealHelp") : T("stacks.fileMissing");
    /// <summary>The server column: the file's <c>currentServer</c>, else the directory's default (ST-006).</summary>
    public string ServerLabel => string.IsNullOrEmpty(Info.CurrentServer) ? T("stacks.serverDefaultShort") : Info.CurrentServer;
    public string ServerTip => string.IsNullOrEmpty(Info.CurrentServer) ? T("stacks.serverDefault") : T("stacks.server", Info.CurrentServer);
    public int Running => Connections.Count(c => c.CanStop);
    public string Summary => HasError ? T("stacks.rowError") : T("stacks.rowSummary", Running, Connections.Count);
    public bool CanUp => !HasError;
    public bool CanDown => Running > 0 || (Info.Orphans?.Length ?? 0) > 0 || HasError;
    /// <summary>The row's one start/stop button: ■ while any connection runs, ▶ otherwise.</summary>
    public bool ShowDown => Running > 0;
    public bool ShowUp => !ShowDown && CanUp;
    /// <summary>"▾": open with profiles, beside the start/stop button, for a file that has any.</summary>
    public bool ShowProfiles => HasProfiles && CanUp;
    public IEnumerable<string> SelectedProfiles => Profiles.Where(p => p.Selected).Select(p => p.Name);

    public bool Expanded
    {
        get => expanded.Contains(Name);
        set
        {
            if (value == Expanded) return;
            if (value) expanded.Add(Name); else expanded.Remove(Name);
            Changed();
        }
    }

    public string ExpandName => T("stacks.expandName", Name);
    public string UpName => T("stacks.upName", Name);
    public string DownName => T("stacks.downName", Name);
    public string ProfilesName => T("stacks.profilesName", Name);
    public string MoreName => T("stacks.moreName", Name);
}

/// <summary>One connection of a stack: the file's short name; the tunnel's full name goes in the tip (ST-030).</summary>
public sealed class StackConnectionRow(StackRow stack, StackConnection info)
{
    public StackRow StackRow { get; } = stack;
    public string Stack => StackRow.Name;
    public StackConnection Info { get; } = info;
    public string Name => Info.Name;
    public string TunnelName => Info.TunnelName;
    public string TunnelTip => T("stacks.tunnelTip", Info.TunnelName);
    public string State => Info.State;
    public bool Connected => State == "connected";
    public bool Failed => State == "failed";
    public bool Retrying => State is "connecting" or "reconnecting";
    public string StateLabel => State switch
    {
        "closed" => T("stacks.state.closed"),
        "connected" => T("tunnel.state.connected"),
        "connecting" => T("tunnel.state.connecting"),
        "reconnecting" => T("tunnel.state.reconnecting"),
        "failed" => T("tunnel.state.failed"),
        "stopped" => T("tunnel.state.stopped"),
        _ => State
    };
    public string Public => Info.Tunnel?.Public is { Length: > 0 } url ? url : "";
    public bool HasPublic => Public.Length > 0;
    public string Profiles => Info.Profiles is { Length: > 0 } profiles ? T("stacks.profiles", string.Join(", ", profiles)) : "";
    public bool HasProfiles => Profiles.Length > 0;
    public bool Auto => Info.ServiceAuto == true;
    public string AutoLabel => T("stacks.autoPort");
    public bool CanStop => State is "connected" or "connecting" or "reconnecting";
    /// <summary>▶ opens this connection alone (with what it depends on, ST-005), even when it has a profile.</summary>
    public bool CanStart => !CanStop && StackRow.CanUp;
    public string StartName => T("stacks.startName", Name);
    public string StopName => T("stacks.stopName", Name);
}

/// <summary>A profile of a stack's file (ST-005), chosen for the next up. The choice outlives the row.</summary>
public sealed class ProfileOption(string name, ISet<string> selected) : ObservableObject
{
    public string Name { get; } = name;
    public bool Selected
    {
        get => selected.Contains(Name);
        set
        {
            if (value == Selected) return;
            if (value) selected.Add(Name); else selected.Remove(Name);
            Changed();
        }
    }
}

/// <summary>One entry of a row's "⋯" menu. An entry that does not apply is disabled, with the reason in its tip.</summary>
public sealed record RowMenuItem(string Label, System.Windows.Input.ICommand Command, object? Parameter, bool Danger = false, bool Enabled = true, string? Tip = null);
