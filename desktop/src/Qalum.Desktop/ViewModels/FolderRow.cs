using System.Collections.ObjectModel;
using Qalum.Api;
using Qalum.Desktop.Localization;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// A folder Desktop keeps in its own list: the root of a local config (CD-090), one row of the folders table with its
/// connections and servers under it when expanded. They are the daemon's merged view for that directory (CD-091), each
/// with the config it comes from. The daemon does not watch local configs, so Desktop reads them again by itself.
/// </summary>
public sealed class FolderRow(string root, ISet<string> expandedFolders) : ObservableObject
{
    private LocalConfigInfo? info;
    private IReadOnlyList<ServerInfo> servers = [];
    private IReadOnlyList<Connection> connections = [];
    private IReadOnlyList<TunnelInfo> tunnels = [];
    private Message problem = Message.Empty;
    private bool loaded;

    /// <summary>The root as Desktop saved it (the directory holding <c>.qalum</c>).</summary>
    public string Root { get; } = root;
    public string Name => Path.GetFileName(Root.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)) is { Length: > 0 } name ? name : Root;
    /// <summary>The root with its parent only (<c>projects\shop</c>); the full path is in the tip.</summary>
    public string ShortRoot => Path.GetDirectoryName(Root.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)) is { Length: > 0 } parent
        && Path.GetFileName(parent) is { Length: > 0 } parentName ? Path.Combine(parentName, Name) : Root;
    /// <summary>The local config file, once the daemon found it.</summary>
    public string File => info?.File ?? Path.Combine(Root, ".qalum", "config");
    public ObservableCollection<FolderServerRow> Servers { get; } = [];
    public ObservableCollection<FolderConnectionRow> Connections { get; } = [];
    /// <summary>The merged current server (CD-091): the one a connection of this folder opens on.</summary>
    public ServerInfo? CurrentServer => servers.FirstOrDefault(s => s.Current == true);
    public string CurrentServerText => CurrentServer is { } current ? T("folders.currentServer", current.Name) : T("folders.noCurrentServer");
    /// <summary>The server column: the folder's current server's name, or a dash.</summary>
    public string ServerLabel => CurrentServer?.Name ?? "—";
    public string Problem => problem.ToString();
    public bool HasProblem => !problem.IsEmpty;
    public bool Loaded => loaded;
    public bool NoConnections => loaded && !HasProblem && Connections.Count == 0;
    public bool NoServers => loaded && !HasProblem && Servers.Count == 0;
    /// <summary>The state column: what the folder holds, or in a word why it cannot be read (the detail is under the row).</summary>
    public string Summary => HasProblem ? problem.Key switch
        {
            "folders.problem.noLocalConfig" => T("folders.rowNoLocalConfig"),
            "folders.problem.missing" => T("folders.rowMissing"),
            _ => T("folders.rowProblem")
        }
        : !loaded ? T("folders.loading")
        : T("folders.rowSummary", connections.Count, servers.Count);
    /// <summary>"在檔案總管中顯示" shows the local config file, so only once the daemon found it.</summary>
    public bool CanReveal => info is not null && !HasProblem;

    public bool Expanded
    {
        get => expandedFolders.Contains(Root);
        set
        {
            if (value == Expanded) return;
            if (value) expandedFolders.Add(Root); else expandedFolders.Remove(Root);
            Changed();
        }
    }

    public string ExpandName => T("folders.expandName", Name);
    public string MoreName => T("folders.moreName", Name);

    /// <summary>The daemon's answer for this folder, or why there is none.</summary>
    public void Apply(LocalConfigInfo? found, IReadOnlyList<ServerInfo> serverList, IReadOnlyList<Connection> connectionList, Message? failure)
    {
        info = found ?? info;
        servers = failure is null ? serverList : [];
        connections = failure is null ? connectionList : [];
        problem = failure ?? Message.Empty;
        loaded = true;
        Rebuild();
    }

    /// <summary>The daemon's tunnels, so each connection row says whether it runs (and offers ■ instead of ▶).</summary>
    public void ApplyTunnels(IReadOnlyList<TunnelInfo> values)
    {
        tunnels = values;
        Replace(Connections, connections.Select(c => new FolderConnectionRow(this, c, TunnelOf(c))));
    }

    /// <summary>The rows word their own texts; a language change makes them again.</summary>
    public void Rebuild()
    {
        Replace(Servers, servers.Select(s => new FolderServerRow(this, s)));
        Replace(Connections, connections.Select(c => new FolderConnectionRow(this, c, TunnelOf(c))));
        foreach (var name in new[] { nameof(File), nameof(CurrentServer), nameof(CurrentServerText), nameof(ServerLabel), nameof(Problem), nameof(HasProblem), nameof(Loaded), nameof(NoConnections), nameof(NoServers), nameof(Summary), nameof(CanReveal), nameof(ExpandName), nameof(MoreName) })
            Changed(name);
    }

    /// <summary>
    /// The tunnel a connection of this folder runs as: by name, of no stack; a local config's connection only as
    /// opened from this folder (<c>scope=local</c>, <c>dir</c> = this root), a user config's as opened from that config.
    /// </summary>
    private TunnelInfo? TunnelOf(Connection connection)
    {
        var local = connection.Source is { Length: > 0 } source && source != "user";
        return tunnels.FirstOrDefault(t => t.Name == connection.Name && string.IsNullOrEmpty(t.Stack) && (local
            ? t.Scope == "local" && t.Dir is { } dir && Services.DesktopSettings.PathComparer.Equals(dir, Root)
            : t.Scope != "local"));
    }

    private static void Replace<T>(ObservableCollection<T> target, IEnumerable<T> values) { target.Clear(); foreach (var value in values) target.Add(value); }
}

/// <summary>Which config a row of a folder comes from, and where a change to it is written.</summary>
public abstract class FolderItemRow(FolderRow folder, string? source)
{
    public FolderRow Folder { get; } = folder;
    /// <summary><c>user</c>, or the local config file's path (CD-091).</summary>
    public string Source { get; } = source ?? "user";
    public bool IsLocal => Source != "user";
    public string SourceLabel => IsLocal ? T("folders.source.local") : T("folders.source.user");
    public string SourceTip => IsLocal ? Source : T("folders.source.userTip");
    /// <summary>
    /// A change goes back to the config the row came from: the local config's rows with <c>scope=local</c>, the user
    /// config's with <c>scope=global</c> (CD-093). Personal settings are never written to the local config.
    /// </summary>
    public ConfigTarget WriteTarget => IsLocal ? ConfigTarget.Local(Folder.Root) : ConfigTarget.Global(Folder.Root);
}

public sealed class FolderServerRow(FolderRow folder, ServerInfo info) : FolderItemRow(folder, info.Source)
{
    public ServerInfo Info { get; } = info;
    public string Name => Info.Name;
    public string Host => Info.Host;
    public bool Current => Info.Current == true;
    public bool CanUse => !Current;
    public string CurrentLabel => T("folders.currentLabel");
    public bool NeedsLogin => Info.DeviceKey != "approved";
    public string LoginName => T("folders.loginName", Name);
    public string MoreName => T("folders.serverMoreName", Name);
    public string KeyState => Info.DeviceKey switch
    {
        "approved" => T("folders.key.approved"),
        "pending" => T("folders.key.pending"),
        "invalid" => T("folders.key.invalid"),
        _ => T("folders.key.none")
    };
}

public sealed class FolderConnectionRow(FolderRow folder, Connection info, TunnelInfo? tunnel = null) : FolderItemRow(folder, info.Source)
{
    public Connection Info { get; } = info;
    /// <summary>The tunnel this connection runs as, from this folder; null when it does not run.</summary>
    public TunnelInfo? Tunnel { get; } = tunnel;
    public string Name => Info.Name;
    public bool Auto => Info.ServiceAuto == true;
    /// <summary>Where it forwards: the fixed address, or the automatic port and the directory it is looked for in.</summary>
    public string Target => Auto
        ? T("folders.autoTarget", string.IsNullOrEmpty(Info.ServiceDir) ? "." : Info.ServiceDir, string.IsNullOrEmpty(Info.ServicePortRange) ? T("folders.anyPort") : Info.ServicePortRange)
        : $"{(string.IsNullOrEmpty(Info.ServiceProtocol) ? "http" : Info.ServiceProtocol)} · {(string.IsNullOrEmpty(Info.ServiceHost) ? "127.0.0.1" : Info.ServiceHost)}:{Info.ServicePort}";
    public string App => string.IsNullOrEmpty(Info.App) ? T("folders.randomApp") : Info.App;
    public bool Running => Tunnel is not null && new TunnelRow(Tunnel).CanDisconnect;
    public bool CanConnect => !Running;
    public bool Connected => Tunnel?.State == "connected";
    public bool Failed => Tunnel?.State == "failed";
    public bool Retrying => Tunnel?.State is "connecting" or "reconnecting";
    public string StateLabel => Tunnel is null ? T("stacks.state.closed") : new TunnelRow(Tunnel).StateLabel;
    public string Public => Tunnel?.Public is { Length: > 0 } url ? url : "";
    public bool HasPublic => Public.Length > 0;
    public string ConnectName => T("folders.connectName", Name);
    public string StopName => T("stacks.stopName", Name);
    public string MoreName => T("folders.connectionMoreName", Name);
}
