using System.Collections.ObjectModel;
using System.Windows.Input;
using Qalum.Api;
using Qalum.Desktop.Localization;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>
/// Stacks (ST-): the daemon records and runs them; Desktop adds a compose file, lists them, and asks for up, down and
/// removal, as Portainer's stacks page does. Remote has no part in stacks (ST-031), so nothing here offers it.
/// </summary>
public sealed partial class MainViewModel
{
    private IReadOnlyList<StackInfo> stackInfos = [];
    private readonly Dictionary<string, HashSet<string>> stackProfiles = new(StringComparer.Ordinal);
    /// <summary>The stacks whose rows are expanded, by name: kept while the list is read again.</summary>
    private readonly HashSet<string> expandedStacks = new(StringComparer.Ordinal);
    private Message stacksProblem = Message.Empty;

    public ObservableCollection<StackRow> Stacks { get; } = [];
    public bool NoStacks => Stacks.Count == 0;
    public string StacksEmptyTitle => Online ? T("stacks.emptyTitle") : UnavailableTitle;
    public string StacksEmptyDescription => Online ? T("stacks.emptyHelp") : UnavailableDescription;
    /// <summary>Why the stacks could not be listed (the daemon refused); the other pages work on.</summary>
    public string StacksProblem => stacksProblem.ToString();
    public bool HasStacksProblem => !stacksProblem.IsEmpty;
    /// <summary>The compose file picker (the window sets it): an absolute file path, or null when cancelled.</summary>
    public Func<Task<string?>> PickStackFileAsync { get; set; } = () => Task.FromResult<string?>(null);
    /// <summary>Whether a compose file is there, for "在檔案總管中顯示" (a test can stand in for the file system).</summary>
    public Func<string, bool> FileExists { get; set; } = File.Exists;

    public ICommand AddStackCommand { get; private set; } = null!;
    public ICommand UpStackCommand { get; private set; } = null!;
    public ICommand DownStackCommand { get; private set; } = null!;
    public ICommand RemoveStackCommand { get; private set; } = null!;
    public ICommand StopStackConnectionCommand { get; private set; } = null!;
    public ICommand StartStackConnectionCommand { get; private set; } = null!;
    public ICommand RevealStackFileCommand { get; private set; } = null!;
    public ICommand CopyStackPathCommand { get; private set; } = null!;
    public ICommand OpenUrlCommand { get; private set; } = null!;
    /// <summary>Puts text on the clipboard (the window sets it).</summary>
    public Func<string, Task> CopyTextAsync { get; set; } = _ => Task.CompletedTask;

    private void InitializeStacks()
    {
        AddStackCommand = Command(AddStackAsync);
        UpStackCommand = new ActionCommand(p => _ = RunOperationAsync(() => UpStackAsync(p as StackRow)));
        DownStackCommand = new ActionCommand(p => _ = RunOperationAsync(() => DownStackAsync(p as StackRow)));
        RemoveStackCommand = new ActionCommand(p => _ = RunOperationAsync(() => RemoveStackAsync(p as StackRow)));
        StopStackConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => StopStackConnectionAsync(p as StackConnectionRow)));
        StartStackConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => StartStackConnectionAsync(p as StackConnectionRow)));
        RevealStackFileCommand = new ActionCommand(p => RevealStackFile(p as StackRow));
        CopyStackPathCommand = new ActionCommand(p => { if (p is StackRow row) _ = RunOperationAsync(() => CopyTextAsync(row.File)); });
        OpenUrlCommand = new ActionCommand(p => { if (p is string { Length: > 0 } url) platform.OpenBrowser(url); });
    }

    /// <summary>
    /// The "⋯" menu of a stack row: show the compose file in the file manager, copy its path, close what a ■ cannot
    /// (orphans, a file that no longer reads), remove. Removing goes down first and leaves the file (ST-012).
    /// </summary>
    public IReadOnlyList<RowMenuItem> StackMenu(StackRow row)
    {
        var items = new List<RowMenuItem>
        {
            new(T("stacks.reveal"), RevealStackFileCommand, row, Enabled: row.FileExists, Tip: row.RevealHelp),
            new(T("stacks.copyPath"), CopyStackPathCommand, row)
        };
        if (!row.ShowDown && row.CanDown) items.Add(new(T("stacks.down"), DownStackCommand, row));
        items.Add(new(T("stacks.remove"), RemoveStackCommand, row, Danger: true));
        return items;
    }

    private async Task ReloadStacksCoreAsync(IDaemonClient active, CancellationToken ct)
    {
        try
        {
            var stacks = await active.GetStacksAsync(ct);
            if (!ReferenceEquals(active, client)) return;
            SetStacksProblem(Message.Empty);
            ApplyStacks(stacks);
        }
        // The daemon refusing to list stacks leaves the other pages working; the stacks page says why.
        catch (DaemonApiException ex) { SetStacksProblem(ErrorMessage(ex)); }
    }

    private void SetStacksProblem(Message value) { stacksProblem = value; Changed(nameof(StacksProblem)); Changed(nameof(HasStacksProblem)); }

    private void ApplyStacks(IReadOnlyList<StackInfo> values)
    {
        stackInfos = values;
        expandedStacks.IntersectWith(values.Select(s => s.Name));
        var rows = values.Select(s => new StackRow(s, FileExists(s.File), ProfilesOf(s.Name), expandedStacks)).ToArray();
        Replace(Stacks, rows);
        Changed(nameof(NoStacks));
    }

    private HashSet<string> ProfilesOf(string stack)
    {
        if (!stackProfiles.TryGetValue(stack, out var chosen)) stackProfiles[stack] = chosen = new(StringComparer.Ordinal);
        return chosen;
    }

    /// <summary>"加入": a compose file the user picked, recorded by the daemon (`POST /stacks {file}`, ST-010).</summary>
    public async Task AddStackAsync()
    {
        var active = Daemon();
        var file = await PickStackFileAsync();
        if (string.IsNullOrWhiteSpace(file)) return;
        var stack = await active.AddStackAsync(new StackRequest { File = file }, lifetime.Token);
        expandedStacks.Add(stack.Name);
        await ReloadAsync(ReloadStacksCoreAsync);
        ShowNotice(new("notice.stackAdded", stack.Name, stack.File));
    }

    /// <summary>
    /// Up, always detached (ST-022): the daemon opens the connections in dependency order and answers once they are
    /// connected. An automatic port with several candidates names its connection; the choice is sent in `pids` and the
    /// up asked again. A server without a key opens the login window.
    /// </summary>
    public async Task UpStackAsync(StackRow? row) => await UpStackAsync(row, null);

    /// <summary>▶ on one connection: up with that connection named, which opens it even with a profile (ST-005).</summary>
    public async Task StartStackConnectionAsync(StackConnectionRow? row)
    {
        if (row is null || !row.CanStart) return;
        await UpStackAsync(row.StackRow, [row.Name]);
    }

    private async Task UpStackAsync(StackRow? row, string[]? connections)
    {
        if (row is null) return;
        var active = Daemon();
        var profiles = connections is null ? row.SelectedProfiles.ToArray() : [];
        var pids = new Dictionary<string, int>(StringComparer.Ordinal);
        while (true)
        {
            try
            {
                await active.UpStackAsync(row.Name, new StackUpRequest { Connections = connections, Profiles = profiles.Length > 0 ? profiles : null, Pids = pids.Count > 0 ? new(pids) : null }, lifetime.Token);
                break;
            }
            catch (DaemonApiException ex) when (ex.ErrorCode == "auto_port_ambiguous" && ex.Details.Candidates is { Length: > 0 } candidates
                && ex.Details.Connection is { Length: > 0 } connection && !pids.ContainsKey(connection))
            {
                if (await ChooseCandidateAsync(T("candidates.forStack", connection, row.Name), candidates) is not { } chosen) { await RefreshAsync(); return; }
                pids[connection] = chosen.Pid;
            }
            catch (DaemonApiException ex) when (ex.ErrorCode is "not_logged_in" or "no_credential" && (LoginServerOf(ex) ?? StackServer(row)) is { } server)
            {
                await RefreshAsync();
                OfferLogin(server);
                return;
            }
            catch (DaemonApiException ex) when (ex.Details.Connection is { Length: > 0 } connection)
            {
                // What opened stays open (ST-021): the list shows it, and the error names the connection that stopped the run.
                await RefreshAsync();
                throw new DesktopException(new("error.stackConnection", connection, ErrorMessage(ex)));
            }
        }
        await RefreshAsync();
        ShowNotice(connections is { Length: 1 } one ? new("notice.connected", row.Connections.FirstOrDefault(c => c.Name == one[0])?.TunnelName ?? one[0]) : new("notice.stackUp", row.Name));
    }

    /// <summary>The server a `not_logged_in` names (`APIError.server`: name and address), which may be only in the stack file.</summary>
    private static ServerInfo? LoginServerOf(DaemonApiException ex) =>
        ex.Details.Server is { Name: { Length: > 0 } name, Host: { Length: > 0 } host } ? new ServerInfo { Name = name, Host = host } : null;

    /// <summary>The server an up opens on when none is asked for: the file's `currentServer`, else the default (ST-006).</summary>
    private ServerInfo? StackServer(StackRow row) =>
        row.Info.CurrentServer is { Length: > 0 } name ? Servers.FirstOrDefault(s => s.Name == name) : DefaultServer;

    public async Task DownStackAsync(StackRow? row)
    {
        if (row is null) return;
        await Daemon().DownStackAsync(row.Name, lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.stackDown", row.Name));
    }

    /// <summary>"移除": the daemon takes the stack down, then forgets it; the compose file is left as it is (ST-012).</summary>
    public async Task RemoveStackAsync(StackRow? row)
    {
        if (row is null) return;
        var active = Daemon();
        if (!await ConfirmAsync(T("confirm.removeStack", row.Name, row.File))) return;
        await active.RemoveStackAsync(row.Name, lifetime.Token);
        stackProfiles.Remove(row.Name);
        await RefreshAsync();
        ShowNotice(new("notice.stackRemoved", row.Name));
    }

    /// <summary>Stops one connection of a stack: its tunnel, by the daemon's full name (`DELETE /tunnels/{name}`).</summary>
    public async Task StopStackConnectionAsync(StackConnectionRow? row)
    {
        if (row is null || !row.CanStop) return;
        await Daemon().DisconnectAsync(row.TunnelName, lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.stopped", row.TunnelName));
    }

    /// <summary>
    /// "在檔案總管中顯示": the platform's file manager shows the compose file; the file is never opened itself. A file that
    /// is no longer there is said so and the list read again.
    /// </summary>
    public void RevealStackFile(StackRow? row)
    {
        if (row is null) return;
        if (!FileExists(row.File))
        {
            ShowError(new("error.stackFileMissing", row.File));
            ApplyStacks(stackInfos);
            return;
        }
        try { platform.RevealInFileManager(row.File); }
        catch (Exception ex) when (ex is ArgumentException or InvalidOperationException or IOException or System.ComponentModel.Win32Exception)
        { ShowError(new("error.revealFailed", row.File, ex.Message)); }
    }
}
