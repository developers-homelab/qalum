using System.Collections.ObjectModel;
using System.Windows.Input;
using Qalum.Api;
using Qalum.Desktop.Localization;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// Folders: local configs (CD-090 … CD-099) read and written through the daemon with `dir` and `scope` (API 1.2).
/// Desktop keeps the list of folders in its own settings.json; the daemon does the finding, merging and checking.
/// </summary>
public sealed partial class MainViewModel
{
    private readonly SemaphoreSlim folderGate = new(1, 1);
    /// <summary>The folders whose rows are expanded, by root: kept while the rows are made again.</summary>
    private readonly HashSet<string> expandedFolders = new(Services.DesktopSettings.PathComparer);

    public ObservableCollection<FolderRow> Folders { get; } = [];
    public bool NoFolders => Folders.Count == 0;
    public string FoldersEmptyTitle => Online ? T("folders.emptyTitle") : UnavailableTitle;
    public string FoldersEmptyDescription => Online ? T("folders.emptyHelp") : UnavailableDescription;
    /// <summary>
    /// How often the folders are read again while their page is open: the daemon does not watch local configs (it only
    /// announces its own writes), so a change made in an editor or by `git pull` shows up this way.
    /// </summary>
    public TimeSpan FolderPollInterval { get; set; } = TimeSpan.FromSeconds(3);

    /// <summary>The folder picker (the window sets it): an absolute directory, or null when cancelled.</summary>
    public Func<Task<string?>> PickFolderAsync { get; set; } = () => Task.FromResult<string?>(null);
    /// <summary>
    /// The choice among automatic-port candidates (CD-095): the window lists port, PID, process and working directory.
    /// The first argument says what is being opened; null is "cancelled".
    /// </summary>
    public Func<string, IReadOnlyList<AutoCandidate>, Task<AutoCandidate?>> ChooseCandidateAsync { get; set; } = (_, _) => Task.FromResult<AutoCandidate?>(null);

    public ICommand AddFolderCommand { get; private set; } = null!;
    public ICommand RemoveFolderCommand { get; private set; } = null!;
    public ICommand FolderConnectCommand { get; private set; } = null!;
    public ICommand NewFolderConnectionCommand { get; private set; } = null!;
    public ICommand EditFolderConnectionCommand { get; private set; } = null!;
    public ICommand DeleteFolderConnectionCommand { get; private set; } = null!;
    public ICommand NewFolderServerCommand { get; private set; } = null!;
    public ICommand EditFolderServerCommand { get; private set; } = null!;
    public ICommand DeleteFolderServerCommand { get; private set; } = null!;
    public ICommand UseFolderServerCommand { get; private set; } = null!;
    public ICommand LoginFolderServerCommand { get; private set; } = null!;
    public ICommand StopFolderConnectionCommand { get; private set; } = null!;
    public ICommand RevealFolderCommand { get; private set; } = null!;

    private void InitializeFolders()
    {
        foreach (var root in settings.Folders ?? []) Folders.Add(NewFolderRow(root));
        AddFolderCommand = Command(AddFolderAsync);
        RemoveFolderCommand = new ActionCommand(p => RemoveFolder(p as FolderRow));
        FolderConnectCommand = new ActionCommand(p => _ = RunOperationAsync(() => ConnectFolderAsync(p as FolderConnectionRow)));
        NewFolderConnectionCommand = new ActionCommand(p => { if (p is FolderRow f) ConnectionEditor = new ConnectionEditorViewModel(null, ConfigTarget.Local(f.Root)); });
        EditFolderConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => EditFolderConnectionAsync(p as FolderConnectionRow)));
        DeleteFolderConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => DeleteFolderConnectionAsync(p as FolderConnectionRow)));
        NewFolderServerCommand = new ActionCommand(p => { if (p is FolderRow f) ServerEditor = new ServerEditorViewModel(null, ConfigTarget.Local(f.Root)); });
        EditFolderServerCommand = new ActionCommand(p => { if (p is FolderServerRow row) ServerEditor = new ServerEditorViewModel(row.Info, row.WriteTarget); });
        DeleteFolderServerCommand = new ActionCommand(p => _ = RunOperationAsync(() => DeleteFolderServerAsync(p as FolderServerRow)));
        UseFolderServerCommand = new ActionCommand(p => _ = RunOperationAsync(() => UseFolderServerAsync(p as FolderServerRow)));
        LoginFolderServerCommand = new ActionCommand(p => { if (p is FolderServerRow row) LoginFolderServer(row); });
        StopFolderConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => StopFolderConnectionAsync(p as FolderConnectionRow)));
        RevealFolderCommand = new ActionCommand(p => RevealFolder(p as FolderRow));
    }

    private FolderRow NewFolderRow(string root)
    {
        var row = new FolderRow(root, expandedFolders);
        row.ApplyTunnels(tunnels);
        return row;
    }

    /// <summary>
    /// The "⋯" menu of a folder row: show its local config in the file manager, take it off the list. The local config
    /// and the tunnels are never touched from here.
    /// </summary>
    public IReadOnlyList<RowMenuItem> FolderMenu(FolderRow row) =>
    [
        new(T("folders.reveal"), RevealFolderCommand, row, Enabled: row.CanReveal, Tip: row.CanReveal ? null : row.Problem),
        new(T("folders.remove"), RemoveFolderCommand, row, Danger: true, Tip: T("folders.removeHelp"))
    ];

    /// <summary>The "⋯" menu of a folder's connection: edit and delete, in the config the connection comes from.</summary>
    public IReadOnlyList<RowMenuItem> FolderConnectionMenu(FolderConnectionRow row) =>
    [
        new(T("common.edit"), EditFolderConnectionCommand, row),
        new(T("common.delete"), DeleteFolderConnectionCommand, row, Danger: true)
    ];

    /// <summary>The "⋯" menu of a folder's server: make it the folder's server, edit, delete.</summary>
    public IReadOnlyList<RowMenuItem> FolderServerMenu(FolderServerRow row)
    {
        var items = new List<RowMenuItem>();
        if (row.CanUse) items.Add(new(T("folders.use"), UseFolderServerCommand, row));
        items.Add(new(T("common.edit"), EditFolderServerCommand, row));
        items.Add(new(T("common.delete"), DeleteFolderServerCommand, row, Danger: true));
        return items;
    }

    /// <summary>
    /// "加入資料夾": the daemon walks up from the chosen directory (`GET /local-config?dir=`) and Desktop keeps the root it
    /// found. Where there is none, Desktop offers to create one there (`POST /local-config`, as `config init`), after
    /// showing the full path of the file it would create.
    /// </summary>
    public async Task AddFolderAsync()
    {
        var active = Daemon();
        var picked = await PickFolderAsync();
        if (string.IsNullOrWhiteSpace(picked)) return;
        LocalConfigInfo info;
        var created = false;
        try { info = await active.FindLocalConfigAsync(picked, lifetime.Token); }
        catch (DaemonApiException ex) when (ex.ErrorCode == "local_config_not_found")
        {
            if (!await ConfirmAsync(T("confirm.initLocalConfig", picked, Path.Combine(picked, ".qalum", "config")))) return;
            info = await active.InitLocalConfigAsync(new LocalConfigInitRequest { Dir = picked }, lifetime.Token);
            created = true;
        }
        if (Folders.FirstOrDefault(f => Services.DesktopSettings.PathComparer.Equals(f.Root, info.Root)) is { } listed)
        {
            listed.Expanded = true;
            ShowNotice(new("notice.folderListed", info.Root));
            return;
        }
        var row = NewFolderRow(info.Root);
        row.Expanded = true;
        Folders.Add(row);
        SaveFolders();
        await ReloadFoldersAsync();
        ShowNotice(created ? new("notice.folderCreated", info.File) : new("notice.folderAdded", info.Root));
    }

    /// <summary>Takes a folder off Desktop's list only: its local config and tunnels are left as they are.</summary>
    public void RemoveFolder(FolderRow? row)
    {
        if (row is null || !Folders.Remove(row)) return;
        row.Expanded = false;
        SaveFolders();
        ShowNotice(new("notice.folderRemoved", row.Root));
    }

    private void SaveFolders()
    {
        settings = settings with { Folders = Folders.Select(f => f.Root).ToArray() };
        SaveSettings();
        Changed(nameof(NoFolders));
    }

    /// <summary>Reads every listed folder again: for each, its local config, then the merged servers and connections.</summary>
    public async Task ReloadFoldersAsync()
    {
        if (client is not { } active || !Online) return;
        var ct = session?.Token ?? lifetime.Token;
        await folderGate.WaitAsync(ct);
        try
        {
            var roots = Folders.Select(f => f.Root).ToArray();
            // The requests run off the UI thread; the rows change on it, after they all answered.
            var answers = await Task.Run(() => Task.WhenAll(roots.Select(root => LoadFolderAsync(active, root, ct))), ct);
            if (!ReferenceEquals(active, client)) return;
            foreach (var answer in answers)
                Folders.FirstOrDefault(f => f.Root == answer.Root)?.Apply(answer.Info, answer.Servers, answer.Connections, answer.Problem);
        }
        finally { folderGate.Release(); }
    }

    private sealed record FolderAnswer(string Root, LocalConfigInfo? Info, IReadOnlyList<ServerInfo> Servers, IReadOnlyList<Connection> Connections, Message? Problem);

    private static async Task<FolderAnswer> LoadFolderAsync(IDaemonClient active, string root, CancellationToken ct)
    {
        try
        {
            var info = await active.FindLocalConfigAsync(root, ct).ConfigureAwait(false);
            var target = ConfigTarget.Merged(info.Root);
            var servers = active.GetServersAsync(target, ct);
            var connections = active.GetConnectionsAsync(target, ct);
            return new(root, info, await servers.ConfigureAwait(false), await connections.ConfigureAwait(false), null);
        }
        // A folder the daemon cannot read is a state of that folder (gone, moved, unreadable), not a failed page.
        catch (DaemonApiException ex) { return new(root, null, [], [], FolderProblem(ex)); }
    }

    private static Message FolderProblem(DaemonApiException ex) => ex.ErrorCode switch
    {
        "local_config_not_found" => new("folders.problem.noLocalConfig"),
        "bad_request" => new("folders.problem.missing", ex.Message),
        _ => ErrorMessage(ex)
    };

    private async Task ReloadFoldersSafelyAsync()
    {
        if (client is null || !Online || Folders.Count == 0) return;
        try { await ReloadFoldersAsync(); }
        catch (OperationCanceledException) { }
        catch (Exception ex) when (IsUnreachable(ex)) { }
        catch (Exception ex) { ShowError(ErrorMessage(ex)); }
    }

    private async Task PollFoldersAsync(CancellationToken ct)
    {
        try
        {
            while (!ct.IsCancellationRequested)
            {
                await Task.Delay(FolderPollInterval, ct);
                if (FoldersPage && Online && !Busy) await ReloadFoldersSafelyAsync();
            }
        }
        catch (OperationCanceledException) { }
    }

    /// <summary>
    /// Opens a folder's connection as `connect` run in that folder (`POST /connections/{name}/connect?dir=`, detached):
    /// the daemon merges, maps server names (CD-092) and finds an automatic port (CD-095). Several candidates
    /// (409 `auto_port_ambiguous`) are listed for the user to choose one, and the choice is sent with `pid`.
    /// </summary>
    public async Task ConnectFolderAsync(FolderConnectionRow? row)
    {
        if (row is null) return;
        var active = Daemon();
        var target = ConfigTarget.Merged(row.Folder.Root);
        int? pid = null;
        while (true)
        {
            try
            {
                await active.ConnectAsync(row.Name, null, target, pid, lifetime.Token);
                break;
            }
            catch (DaemonApiException ex) when (ex.ErrorCode == "auto_port_ambiguous" && pid is null && ex.Details.Candidates is { Length: > 0 } candidates)
            {
                if (await ChooseCandidateAsync(T("candidates.forConnection", row.Name, row.Folder.Root), candidates) is not { } chosen) return;
                pid = chosen.Pid;
            }
            catch (DaemonApiException ex) when (ex.ErrorCode is "not_logged_in" or "no_credential" && (LoginServerOf(ex) ?? row.Folder.CurrentServer) is { } server)
            {
                OfferLogin(server);
                return;
            }
        }
        await RefreshAsync(); Navigate("tunnels");
        SelectedTunnel = VisibleTunnels.FirstOrDefault(t => t.Name == row.Name);
        ShowNotice(new("notice.connected", row.Name));
    }

    /// <summary>A server without an approved key: the login window opens for it (by address when it is not the user's).</summary>
    private void OfferLogin(ServerInfo server)
    {
        var saved = Servers.FirstOrDefault(s => s.Name == server.Name && s.Host == server.Host);
        ShowNotice(new("notice.loginFirst", server.Name));
        ShowLogin(saved ?? server, byAddress: saved is null);
    }

    /// <summary>■ on a folder's connection: its tunnel, closed by name (`DELETE /tunnels/{name}`).</summary>
    public async Task StopFolderConnectionAsync(FolderConnectionRow? row)
    {
        if (row?.Tunnel is not { } tunnel || !row.Running) return;
        await Daemon().DisconnectAsync(tunnel.Name, lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.stopped", tunnel.Name));
    }

    /// <summary>"在檔案總管中顯示": the file manager shows the folder's local config file; nothing is opened.</summary>
    public void RevealFolder(FolderRow? row)
    {
        if (row is null) return;
        if (!row.CanReveal || !FileExists(row.File)) { ShowError(new("error.folderFileMissing", row.File)); return; }
        try { platform.RevealInFileManager(row.File); }
        catch (Exception ex) when (ex is ArgumentException or InvalidOperationException or IOException or System.ComponentModel.Win32Exception)
        { ShowError(new("error.revealFailed", row.File, ex.Message)); }
    }

    public void LoginFolderServer(FolderServerRow row) => ShowLogin(Servers.FirstOrDefault(s => s.Name == row.Name && s.Host == row.Host) ?? row.Info,
        byAddress: !Servers.Any(s => s.Name == row.Name && s.Host == row.Host));

    public async Task EditFolderConnectionAsync(FolderConnectionRow? row)
    {
        if (row is null) return;
        var saved = await Daemon().GetConnectionAsync(row.Name, row.WriteTarget, lifetime.Token);
        ConnectionEditor = new ConnectionEditorViewModel(saved, row.WriteTarget) { TunnelRunning = TunnelLive(saved.Name) };
    }

    public async Task DeleteFolderConnectionAsync(FolderConnectionRow? row)
    {
        if (row is null) return;
        var active = Daemon();
        if (!await ConfirmAsync(T("confirm.deleteFolderConnection", row.Name, row.IsLocal ? row.Source : T("folders.source.user")))) return;
        await active.RemoveConnectionAsync(row.Name, row.WriteTarget, lifetime.Token);
        await RefreshAsync();
        await ReloadFoldersAsync();
        ShowNotice(new("notice.connectionDeleted", row.Name));
    }

    public async Task DeleteFolderServerAsync(FolderServerRow? row)
    {
        if (row is null) return;
        var active = Daemon();
        if (!await ConfirmAsync(T("confirm.removeFolderServer", row.Name, row.IsLocal ? row.Source : T("folders.source.user")))) return;
        await active.RemoveServerAsync(row.Name, row.WriteTarget, lifetime.Token);
        await RefreshAsync();
        await ReloadFoldersAsync();
        ShowNotice(new("notice.serverRemoved", row.Name));
    }

    /// <summary>
    /// "設為這個資料夾的伺服器": the local config's `currentServer` (`config server use` there, CD-093). A server of the user
    /// config is written into the local config by name and address; never its key.
    /// </summary>
    public async Task UseFolderServerAsync(FolderServerRow? row)
    {
        if (row is null) return;
        await Daemon().UseServerAsync(row.Name, ConfigTarget.Local(row.Folder.Root), lifetime.Token);
        await ReloadFoldersAsync();
        ShowNotice(new("notice.folderServer", row.Name, row.Folder.Root));
    }
}
