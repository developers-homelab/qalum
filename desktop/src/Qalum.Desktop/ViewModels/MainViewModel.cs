using System.Collections.ObjectModel;
using System.Reflection;
using System.Windows.Input;
using System.Threading.Channels;
using Avalonia.Media.Imaging;
using Qalum.Api;
using Qalum.Desktop.Localization;
using Qalum.Desktop.Scenery;
using Qalum.Desktop.Services;
using QRCoder;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop.ViewModels;

/// <summary>One entry of the language picker: the tag and the language's name in itself.</summary>
public sealed record LanguageOption(string Tag, string Name);

/// <summary>A failure Desktop words itself (in the current language when shown).</summary>
public sealed class DesktopException(Message text) : IOException(text.ToString())
{
    public Message Text { get; } = text;
}

public sealed partial class MainViewModel : ObservableObject, IAsyncDisposable
{
    private readonly IDesktopPlatform platform;
    private readonly SettingsStore settingsStore;
    private readonly Func<string, IDaemonClient> clientFactory;
    private readonly Func<string?> locateCli;
    private readonly Func<DaemonEndpoint> resolveEndpoint;
    private string? cliPath;
    private string endpointAddress = "";
    private readonly CancellationTokenSource lifetime = new();
    private readonly SemaphoreSlim refreshGate = new(1, 1);
    private CancellationTokenSource? session, logsCancellation, loginCancellation, pairingCancellation;
    private Task? monitorTask;
    private IDaemonClient? client;
    private IReadOnlyList<TunnelInfo> tunnels = [];
    private readonly Queue<string> logBuffer = new();
    private readonly Channel<(string Title, string Body)> notifications = Channel.CreateBounded<(string, string)>(new BoundedChannelOptions(16) { FullMode = BoundedChannelFullMode.DropOldest, SingleReader = true });
    private readonly Task notificationTask;
    private string? logTunnelName;
    private int logCharacters;
    private bool logsDirty;
    private DesktopSettings settings;
    private string page = "tunnels", search = "", daemonVersion = "—", socket = "";
    // Texts Desktop words itself are kept as messages and rendered when shown, so a language change reaches them too.
    private Message error = Message.Empty, notice = Message.Empty, daemonState = new("daemon.state.notConnected"), idle = Message.Empty;
    private Message daemonHelp = Message.Empty, logs = new("logs.pick"), loginStatus = Message.Empty, loginPrompt = Message.Empty, pairingStatus = Message.Empty;
    private string configHome = "";
    private bool configHomeMissing;
    private ConnectionEditorViewModel? connectionEditor;
    private ServerEditorViewModel? serverEditor;
    private int daemonPid;
    private bool busy, online, mismatch, followLogs = true, loginOpen, loginRunning, loginQuestion, disposed, updatingTunnels, updatingRemote, loginNewKey;
    private TunnelRow? selectedTunnel;
    private Connection? selectedConnection;
    private ServerInfo? selectedServer;
    private string? defaultServerName;
    private CredentialRow? selectedCredential;
    private RemoteRow? selectedRemote;
    private bool pairingOpen, pairingRunning;
    private string pairingUrl = "", pairingCode = "", pairingServer = "";
    private Bitmap? pairingQr;
    private string loginServer = "", loginLabel = Environment.MachineName;
    private string? loginAddress;
    private string loginId = "", loginUrl = "", loginAnswer = "", fingerprint = "";
    private Bitmap? qr;
    private int loginQuestionGeneration;

    /// <summary>
    /// Desktop is a plugin: it talks to the daemon over its API and nothing else. It never starts a
    /// process of the CLI and never reads the CLI's files (D1); a daemon that is not running it can only ask the
    /// operating system to start, through the boot entry the installer registered (DT-070).
    /// </summary>
    public MainViewModel(IDesktopPlatform platform, SettingsStore settingsStore,
        Func<string, IDaemonClient>? clientFactory = null, Func<string?>? locateCli = null, Func<DaemonEndpoint>? resolveEndpoint = null)
    {
        this.platform = platform; this.settingsStore = settingsStore;
        this.locateCli = locateCli ?? CliPresence.Locate;
        this.resolveEndpoint = resolveEndpoint ?? DaemonEndpoint.Resolve;
        this.clientFactory = clientFactory ?? (path => new DaemonClient(path));
        notificationTask = ProcessNotificationsAsync();
        settings = settingsStore.Load();
        try { settings = settings with { AutoStart = platform.GetAutoStart() }; }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or System.Security.SecurityException) { error = Message.Plain(ex.Message); }
        Text.Current.LanguageChanged += Relocalize;
        NavigateCommand = new ActionCommand(p => Navigate(p?.ToString() ?? "tunnels"));
        RefreshCommand = Command(RefreshAsync);
        StopCommand = Command(StopDaemonAsync);
        ConnectCommand = new ActionCommand(p => _ = RunOperationAsync(() => ConnectAsync(p as Connection ?? SelectedConnection)));
        DisconnectCommand = new ActionCommand(p => _ = RunOperationAsync(() => DisconnectAsync(p as TunnelRow ?? SelectedTunnel)));
        InspectorCommand = Command(OpenInspectorAsync);
        // V6: the sidebar opens the default server's console; a server row's "⋯" opens that server's.
        ConsoleCommand = new ActionCommand(p => _ = RunOperationAsync(() => OpenConsoleAsync(p is null ? DefaultServer : ServerOf(p))));
        QuickConnectCommand = new ActionCommand(p => _ = RunOperationAsync(() => ConnectAsync(p as Connection, DefaultServer)));
        ShowLoginCommand = new ActionCommand(p => { if (ServerOf(p) is { } s) ShowLogin(s); });
        ChangeIdentityCommand = new ActionCommand(p => { if (ServerOf(p) is not { } s) return; var active = LoginRunning; ShowLogin(s); if (!active) LoginNewKey = true; });
        LogoutCommand = new ActionCommand(p => _ = RunOperationAsync(() => LogoutAsync(p as CredentialRow ?? SelectedCredential)));
        BeginLoginCommand = new ActionCommand(_ => _ = BeginLoginAsync());
        AnswerLoginCommand = Command(AnswerLoginAsync);
        CancelLoginCommand = new ActionCommand(_ => _ = CancelLoginAsync());
        OpenApprovalCommand = Command(() => { platform.OpenBrowser(LoginUrl); return Task.CompletedTask; });
        DismissErrorCommand = new ActionCommand(_ => ShowError(Message.Empty));
        PairRemoteCommand = new ActionCommand(p => _ = PairRemoteAsync(p as RemoteRow ?? SelectedRemote));
        OpenPairingCommand = Command(() => { platform.OpenBrowser(PairingUrl); return Task.CompletedTask; });
        CancelPairingCommand = new ActionCommand(_ => CancelPairing());
        DisconnectAllCommand = Command(DisconnectAllAsync);
        NewConnectionCommand = new ActionCommand(_ => ConnectionEditor = new ConnectionEditorViewModel());
        EditConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => EditConnectionAsync(p as Connection ?? SelectedConnection)));
        SaveConnectionCommand = new ActionCommand(_ => _ = SaveConnectionAsync());
        CancelConnectionEditCommand = new ActionCommand(_ => ConnectionEditor = null);
        DeleteConnectionCommand = new ActionCommand(p => _ = RunOperationAsync(() => DeleteConnectionAsync(p as Connection ?? SelectedConnection)));
        NewServerCommand = new ActionCommand(_ => ServerEditor = new ServerEditorViewModel());
        EditServerCommand = new ActionCommand(p => { if (ServerOf(p) is { } s) ServerEditor = new ServerEditorViewModel(s); });
        SaveServerCommand = new ActionCommand(_ => _ = SaveServerAsync());
        CancelServerEditCommand = new ActionCommand(_ => ServerEditor = null);
        DeleteServerCommand = new ActionCommand(p => _ = RunOperationAsync(() => DeleteServerAsync(ServerOf(p))));
        UseServerCommand = new ActionCommand(p => _ = RunOperationAsync(() => UseServerAsync(ServerOf(p))));
        DiagnosticsCommand = Command(RunDiagnosticsAsync);
        StartDaemonCommand = Command(StartDaemonAsync);
        InitializeFolders();
        InitializeStacks();
    }

    private ICommand Command(Func<Task> action) => new ActionCommand(_ => _ = RunOperationAsync(action));
    public ICommand NavigateCommand { get; }
    public ICommand RefreshCommand { get; }
    public ICommand StopCommand { get; }
    public ICommand ConnectCommand { get; }
    public ICommand DisconnectCommand { get; }
    public ICommand InspectorCommand { get; }
    public ICommand ConsoleCommand { get; }
    /// <summary>The tray's quick connect: always through the default server, whatever the picker shows.</summary>
    public ICommand QuickConnectCommand { get; }
    public ICommand ShowLoginCommand { get; }
    public ICommand BeginLoginCommand { get; }
    public ICommand AnswerLoginCommand { get; }
    public ICommand CancelLoginCommand { get; }
    public ICommand OpenApprovalCommand { get; }
    public ICommand DismissErrorCommand { get; }
    public ICommand ChangeIdentityCommand { get; }
    public ICommand LogoutCommand { get; }
    public ICommand PairRemoteCommand { get; }
    public ICommand OpenPairingCommand { get; }
    public ICommand CancelPairingCommand { get; }
    public ICommand DisconnectAllCommand { get; }
    public ICommand NewConnectionCommand { get; }
    public ICommand EditConnectionCommand { get; }
    public ICommand SaveConnectionCommand { get; }
    public ICommand CancelConnectionEditCommand { get; }
    public ICommand DeleteConnectionCommand { get; }
    public ICommand NewServerCommand { get; }
    public ICommand EditServerCommand { get; }
    public ICommand SaveServerCommand { get; }
    public ICommand CancelServerEditCommand { get; }
    public ICommand DeleteServerCommand { get; }
    public ICommand UseServerCommand { get; }
    public ICommand DiagnosticsCommand { get; }
    public ObservableCollection<DiagnosticResult> DiagnosticResults { get; } = [];
    public ObservableCollection<TunnelRow> VisibleTunnels { get; } = [];
    public ObservableCollection<Connection> Connections { get; } = [];
    public ObservableCollection<ServerInfo> Servers { get; } = [];
    public ObservableCollection<CredentialRow> Credentials { get; } = [];
    public ObservableCollection<RemoteRow> RemoteServers { get; } = [];
    public ObservableCollection<RemotePermissionRow> RemotePermissions { get; } = [];
    public event Action? StateChanged;
    public event Action? AppearanceChanged;
    public Func<string, Task<bool>> ConfirmAsync { get; set; } = _ => Task.FromResult(false);
    public string AppVersion => typeof(MainViewModel).Assembly.GetCustomAttribute<AssemblyInformationalVersionAttribute>()?.InformationalVersion.Split('+')[0] ?? "v0.8.0-dev";
    public bool Busy { get => busy; private set { Set(ref busy, value); Changed(nameof(CanOperate)); Changed(nameof(CanDisconnect)); StateChanged?.Invoke(); } }
    public bool Online { get => online; private set { Set(ref online, value); Changed(nameof(CanOperate)); Changed(nameof(Offline)); OfflineChanged(); StateChanged?.Invoke(); } }
    public bool Offline => !Online;
    public bool CanOperate => Online && !Busy;
    public bool VersionMismatch { get => mismatch; private set => Set(ref mismatch, value); }
    public string DaemonState => daemonState.ToString();
    private void SetDaemonState(Message value) { daemonState = value; Changed(nameof(DaemonState)); Changed(nameof(OfflineTitle)); StateChanged?.Invoke(); }
    public string DaemonVersion { get => daemonVersion; private set => Set(ref daemonVersion, value); }
    public string Socket { get => socket; private set => Set(ref socket, value); }
    /// <summary>The CLI configuration directory the daemon serves, or what to do when the daemon does not say.</summary>
    public string ConfigHome => configHomeMissing ? T("settings.configHomeMissing") : configHome;
    private void SetConfigHome(string value, bool missing = false) { configHome = value; configHomeMissing = missing; Changed(nameof(ConfigHome)); }
    public int DaemonPid { get => daemonPid; private set => Set(ref daemonPid, value); }
    /// <summary>The installed CLI's path (D9: found on the PATH, never executed), or the instruction to install it.</summary>
    public string CliPath => cliPath ?? CliPresence.MissingMessage;
    public bool CliMissing => cliPath is null;
    /// <summary>What to do while the daemon cannot be reached; after a start request, how it went (DT-070).</summary>
    public string DaemonHelp => daemonHelp.ToString();
    private void SetDaemonHelp(Message value) { daemonHelp = value; Changed(nameof(DaemonHelp)); Changed(nameof(HasDaemonHelp)); }
    public bool HasDaemonHelp => !daemonHelp.IsEmpty;
    public static string DaemonOfflineState => T("daemon.state.notRunning");
    public static string DaemonOfflineHelp => T("daemon.help.offline");
    /// <summary>How long to wait between connection attempts while the daemon is unreachable.</summary>
    public TimeSpan RetryDelay { get => retryDelay; set { Set(ref retryDelay, value); Changed(nameof(OfflineRetryText)); } }
    private TimeSpan retryDelay = TimeSpan.FromSeconds(3);

    // V11: why the daemon's data cannot be read; None while connected or before the first attempt has ended.
    private enum OfflineKind { None, NotRunning, Incompatible, NoEndpoint, ConnectionLost }
    private OfflineKind offlineReason;
    private OfflineKind OfflineReason { get => offlineReason; set { if (offlineReason == value) return; offlineReason = value; OfflineChanged(); } }
    private static string ReasonText(OfflineKind kind) => kind switch
    {
        OfflineKind.NotRunning => T("offline.reason.notRunning"),
        OfflineKind.Incompatible => T("offline.reason.incompatible"),
        OfflineKind.NoEndpoint => T("offline.reason.noEndpoint"),
        OfflineKind.ConnectionLost => T("offline.reason.connectionLost"),
        _ => ""
    };
    /// <summary>V11: the block above every page while the daemon's data cannot be read (after the first attempt failed).</summary>
    public bool ShowOfflineBlock => Offline && OfflineReason != OfflineKind.None;
    public string OfflineTitle => startingDaemon ? T("daemon.state.starting") : OfflineReason == OfflineKind.NotRunning ? DaemonOfflineState : DaemonState;

    // --- DT-070: starting the daemon through its boot entry (never the CLI) ---

    private string? daemonScope;
    private bool startingDaemon, triedStartingDaemon;
    private DateTime startRequestedAt;
    private Message? startHelp;
    /// <summary>How long a requested start may take before Desktop says the daemon did not answer.</summary>
    public TimeSpan StartPatience { get; set; } = TimeSpan.FromSeconds(30);
    public ICommand StartDaemonCommand { get; private set; } = null!;
    /// <summary>The offline block's and the tray's "啟動 daemon": only while no daemon runs and no start is under way.</summary>
    public bool CanStartDaemon => Offline && OfflineReason == OfflineKind.NotRunning && !startingDaemon && daemonScope is not null;
    public bool StartingDaemon => startingDaemon;
    private void SetStartingDaemon(bool value)
    {
        startingDaemon = value;
        Changed(nameof(StartingDaemon)); Changed(nameof(CanStartDaemon)); Changed(nameof(OfflineTitle)); StateChanged?.Invoke();
    }

    /// <summary>
    /// Asks the operating system to run the daemon's boot entry (the one the installer registers with
    /// <c>qalum daemon autostart enable</c>), then keeps retrying as before; the outcome is the block's help text.
    /// Desktop does this once by itself when it starts and finds no daemon, and again whenever the user asks.
    /// </summary>
    public async Task StartDaemonAsync()
    {
        if (daemonScope is not { } scope || Online || startingDaemon) return;
        triedStartingDaemon = true;
        SetStartingDaemon(true);
        DaemonStartResult result;
        try { result = await platform.StartDaemonAsync(scope, lifetime.Token); }
        catch (OperationCanceledException) { SetStartingDaemon(false); return; }
        catch (Exception ex) { result = new(DaemonStartOutcome.Failed, ex.Message); }
        if (Online) { SetStartingDaemon(false); return; }
        if (result.Outcome == DaemonStartOutcome.Requested)
        {
            startRequestedAt = DateTime.UtcNow;
            startHelp = new("daemon.help.starting");
            SetDaemonHelp(startHelp);
            return;
        }
        startHelp = result.Outcome switch
        {
            DaemonStartOutcome.NotRegistered => new("daemon.help.notRegistered"),
            DaemonStartOutcome.NotPermitted => new("daemon.help.notPermitted", result.Detail),
            DaemonStartOutcome.NeedsAdministrator => new("daemon.help.needsAdmin", result.Detail),
            _ => new("daemon.help.startFailed", result.Detail)
        };
        SetStartingDaemon(false);
        SetDaemonState(new("daemon.state.notRunning"));
        SetDaemonHelp(startHelp);
    }
    public static string OfflineExplanation => T("offline.explanation");
    /// <summary>Desktop keeps trying, except when there is no endpoint to try.</summary>
    public bool OfflineRetries => OfflineReason is OfflineKind.NotRunning or OfflineKind.Incompatible or OfflineKind.ConnectionLost;
    public string OfflineRetryText => T("offline.retry", Math.Max(1, (int)Math.Round(RetryDelay.TotalSeconds)));
    /// <summary>V11: an empty page while offline says it cannot read, never that nothing is saved.</summary>
    public string UnavailableTitle => OfflineReason == OfflineKind.None ? T("offline.connecting") : T("offline.unavailable", ReasonText(OfflineReason));
    public static string UnavailableDescription => T("offline.unavailableHelp");

    private void OfflineChanged()
    {
        foreach (var name in new[] { nameof(ShowOfflineBlock), nameof(OfflineTitle), nameof(OfflineRetries), nameof(UnavailableTitle), nameof(Summary), nameof(CanStartDaemon),
            nameof(EmptyTitle), nameof(EmptyDescription), nameof(ConnectionsEmptyTitle), nameof(ConnectionsEmptyDescription),
            nameof(ServersEmptyTitle), nameof(ServersEmptyDescription), nameof(RemoteEmptyTitle), nameof(RemoteEmptyDescription), nameof(RemotePermissionsEmptyText),
            nameof(FoldersEmptyTitle), nameof(FoldersEmptyDescription), nameof(StacksEmptyTitle), nameof(StacksEmptyDescription) })
            Changed(name);
    }
    public ConnectionEditorViewModel? ConnectionEditor { get => connectionEditor; private set => Set(ref connectionEditor, value); }
    public ServerEditorViewModel? ServerEditor { get => serverEditor; private set => Set(ref serverEditor, value); }
    public bool HasDiagnosticResults => DiagnosticResults.Count > 0;
    public string ConnectionsSource => T("connections.source");
    public string Idle => idle.ToString();
    private void SetIdle(Message value) { idle = value; Changed(nameof(Idle)); }
    public string Error => error.ToString();
    public bool HasError => !error.IsEmpty;
    private void ShowError(Message value) { error = value; Changed(nameof(Error)); Changed(nameof(HasError)); }
    public string Notice => notice.ToString();
    public bool HasNotice => !notice.IsEmpty;
    private void ShowNotice(Message value) { notice = value; Changed(nameof(Notice)); Changed(nameof(HasNotice)); }

    // --- Language: Desktop's own preference (as the console's), applied at once ---

    public IReadOnlyList<LanguageOption> Languages { get; } =
        Localization.Languages.All.Select(tag => new LanguageOption(tag, Localization.Languages.NativeName(tag))).ToArray();
    /// <summary>The language picker. Choosing saves it in Desktop's preferences and switches every text now.</summary>
    public LanguageOption SelectedLanguage
    {
        get => Languages.FirstOrDefault(l => l.Tag == Text.Current.Language) ?? Languages[0];
        set
        {
            if (value is null || value.Tag == Text.Current.Language) return;
            settings = settings with { Language = value.Tag };
            SaveSettings();
            Text.Current.Use(value.Tag);
        }
    }

    /// <summary>
    /// The language changed (here or in another window's picker): every text this view model words is read again,
    /// and the rows that word their own texts are made again or told to.
    /// </summary>
    private void Relocalize()
    {
        foreach (var property in typeof(MainViewModel).GetProperties().Where(p => p.PropertyType == typeof(string) && p.GetIndexParameters().Length == 0))
            Changed(property.Name);
        Changed(nameof(SelectedLanguage));
        FilterTunnels();
        var credential = SelectedCredential?.Server;
        Replace(Credentials, Credentials.Select(c => new CredentialRow(c.Info, c.Current)).ToArray());
        SelectedCredential = Credentials.FirstOrDefault(c => c.Server == credential) ?? Credentials.FirstOrDefault();
        foreach (var row in RemoteServers) row.Relocalize();
        foreach (var row in RemotePermissions) row.Relocalize();
        ConnectionEditor?.Relocalize();
        ServerEditor?.Relocalize();
        foreach (var folder in Folders) folder.Rebuild();
        ApplyStacks(stackInfos);
        StateChanged?.Invoke();
    }
    public string Page => page;
    public bool TunnelsPage => page == "tunnels";
    public bool ConnectionsPage => page == "connections";
    public bool FoldersPage => page == "folders";
    public bool StacksPage => page == "stacks";
    public bool ServersPage => page == "servers";
    public bool RemotePage => page == "remote";
    public bool SettingsPage => page == "settings";
    public string PageTitle => page switch { "connections" => T("nav.connections"), "folders" => T("nav.folders"), "stacks" => T("nav.stacks"), "servers" => T("nav.servers"), "remote" => T("nav.remote"), "settings" => T("nav.settings"), _ => T("nav.tunnels") };
    public string PageDescription => page switch { "connections" => T("page.connections"), "folders" => T("page.folders"), "stacks" => T("page.stacks"), "servers" => T("page.servers"), "remote" => T("page.remote"), "settings" => T("page.settings"), _ => T("page.tunnels") };
    public string Summary => Offline ? T("summary.offline") : T("summary.online", tunnels.Count(t => t.State == "connected"), tunnels.Count(t => t.State == "reconnecting"), Connections.Count);
    public bool NoTunnels => VisibleTunnels.Count == 0;
    public IEnumerable<TunnelRow> AllTunnels => tunnels.Select(t => new TunnelRow(t));
    public bool NoConnections => Connections.Count == 0;
    public bool NoServers => Servers.Count == 0;
    public string EmptyTitle => Offline ? UnavailableTitle : search.Length == 0 ? T("tunnels.emptyTitle") : T("tunnels.noMatchTitle");
    public string EmptyDescription => Offline ? UnavailableDescription : search.Length == 0 ? T("tunnels.emptyHelp") : T("tunnels.noMatchHelp");
    public string ConnectionsEmptyTitle => Online ? T("connections.emptyTitle") : UnavailableTitle;
    public string ConnectionsEmptyDescription => Online ? T("connections.emptyHelp") : UnavailableDescription;
    public string RemoteEmptyTitle => Online ? T("remote.emptyTitle") : UnavailableTitle;
    public string RemoteEmptyDescription => Online ? T("remote.emptyHelp") : UnavailableDescription;
    public string RemotePermissionsEmptyText => Online ? T("remote.permissionsEmpty") : UnavailableTitle;
    public string Search { get => search; set { if (Set(ref search, value)) FilterTunnels(); } }
    public TunnelRow? SelectedTunnel
    {
        get => selectedTunnel;
        set
        {
            if (updatingTunnels) return;
            var oldName = selectedTunnel?.Name;
            if (!Set(ref selectedTunnel, value)) return;
            Changed(nameof(HasSelection)); Changed(nameof(CanDisconnect)); Changed(nameof(CanOpenPublic));
            if (oldName != value?.Name) RestartLogs();
        }
    }
    public bool HasSelection => SelectedTunnel != null;
    public bool CanDisconnect => CanOperate && SelectedTunnel?.CanDisconnect == true;
    public bool CanOpenPublic => SelectedTunnel?.Info.Public is { Length: > 0 };
    public Connection? SelectedConnection { get => selectedConnection; set => Set(ref selectedConnection, value); }
    /// <summary>The server the saved connections page connects through; it follows the default server (V6).</summary>
    public ServerInfo? SelectedServer { get => selectedServer; set => Set(ref selectedServer, value); }
    /// <summary>The default server (`config server use`), as the daemon last listed it.</summary>
    public ServerInfo? DefaultServer => Servers.FirstOrDefault(s => s.Current == true);
    public CredentialRow? SelectedCredential { get => selectedCredential; set { Set(ref selectedCredential, value); Changed(nameof(HasCredentialSelection)); } }
    public bool HasCredentialSelection => SelectedCredential != null;
    public bool NoCredentials => Credentials.Count == 0;
    /// <summary>The servers page with no rows: nothing saved yet, or no daemon to ask.</summary>
    public string ServersEmptyTitle => Online ? T("servers.emptyTitle") : UnavailableTitle;
    public string ServersEmptyDescription => Online ? T("servers.emptyHelp") : UnavailableDescription;

    /// <summary>
    /// The "⋯" menu of a server row, by its key's state. Entries that do not apply are left out, not
    /// disabled: changing the account needs an approved key, logging out needs a stored one, and the
    /// default server cannot be made the default again.
    /// </summary>
    public IReadOnlyList<ServerMenuItem> ServerMenu(CredentialRow row)
    {
        var items = new List<ServerMenuItem>();
        items.Add(new(T("serverMenu.console"), ConsoleCommand, row));
        if (row.CanChangeIdentity) items.Add(new(T("serverMenu.changeIdentity"), ChangeIdentityCommand, row));
        if (row.CanLogout) items.Add(new(T("serverMenu.logout"), LogoutCommand, row, Danger: true));
        items.Add(new(T("serverMenu.edit"), EditServerCommand, row));
        if (row.CanUseAsDefault) items.Add(new(T("serverMenu.useAsDefault"), UseServerCommand, row));
        items.Add(new(T("serverMenu.remove"), DeleteServerCommand, row, Danger: true));
        return items;
    }
    public RemoteRow? SelectedRemote
    {
        get => selectedRemote;
        set
        {
            if (updatingRemote) return;
            var previous = selectedRemote?.Server;
            if (!Set(ref selectedRemote, value)) return;
            Changed(nameof(HasRemoteSelection));
            if (previous != value?.Server) _ = LoadRemotePermissionsSafelyAsync();
        }
    }
    public bool HasRemoteSelection => SelectedRemote != null;
    public bool NoRemoteServers => RemoteServers.Count == 0;
    public bool NoRemotePermissions => RemotePermissions.Count == 0;
    public bool PairingOpen { get => pairingOpen; private set => Set(ref pairingOpen, value); }
    public bool PairingRunning { get => pairingRunning; private set => Set(ref pairingRunning, value); }
    public string PairingServer { get => pairingServer; private set => Set(ref pairingServer, value); }
    public string PairingUrl { get => pairingUrl; private set { Set(ref pairingUrl, value); Changed(nameof(HasPairingUrl)); } }
    public bool HasPairingUrl => PairingUrl.Length > 0;
    public string PairingCode { get => pairingCode; private set => Set(ref pairingCode, value); }
    public string PairingStatus => pairingStatus.ToString();
    private void SetPairingStatus(Message value) { pairingStatus = value; Changed(nameof(PairingStatus)); }
    public Bitmap? PairingQr { get => pairingQr; private set { var old = pairingQr; Set(ref pairingQr, value); old?.Dispose(); } }
    public string Logs => logs.ToString();
    private void SetLogs(Message value) { logs = value; Changed(nameof(Logs)); }
    public bool FollowLogs { get => followLogs; set { if (Set(ref followLogs, value)) RestartLogs(); } }
    public string Daylight => settings.Daylight;
    public string ResolvedPhase => Solar.ResolvePhase(Daylight, DateTimeOffset.Now, Daylight == "auto" ? SystemTimeZoneLocation.Locate(DateTimeOffset.Now) : null);
    public bool Motion { get => settings.Motion; set { settings = settings with { Motion = value }; SaveSettings(); Changed(); AppearanceChanged?.Invoke(); } }
    public int DaylightIndex { get => Array.IndexOf(new[] { "auto", "dawn", "day", "dusk", "night" }, Daylight); set { if (value is < 0 or > 4) return; settings = settings with { Daylight = new[] { "auto", "dawn", "day", "dusk", "night" }[value] }; SaveSettings(); Changed(); Changed(nameof(Daylight)); Changed(nameof(ResolvedPhase)); AppearanceChanged?.Invoke(); } }
    public bool NotificationsEnabled { get => settings.NotificationsEnabled; set { settings = settings with { NotificationsEnabled = value }; SaveSettings(); Changed(); } }
    public bool CloseToTray { get => settings.CloseToTray; set { settings = settings with { CloseToTray = value }; SaveSettings(); Changed(); } }
    public bool StartMinimized { get => settings.StartMinimized; set { settings = settings with { StartMinimized = value }; SaveSettings(); Changed(); } }
    public bool AutoStart
    {
        get => settings.AutoStart;
        set
        {
            try { platform.SetAutoStart(value); settings = settings with { AutoStart = platform.GetAutoStart() }; SaveSettings(); }
            catch (Exception ex) { ShowError(new("error.autoStart", ex.Message)); }
            Changed();
        }
    }
    public bool LoginOpen { get => loginOpen; private set => Set(ref loginOpen, value); }
    public bool LoginRunning { get => loginRunning; private set { Set(ref loginRunning, value); Changed(nameof(CanBeginLogin)); } }
    public bool LoginNewKey { get => loginNewKey; set => Set(ref loginNewKey, value); }
    public bool CanBeginLogin => Online && !LoginRunning;
    /// <summary>The saved server being logged in to; a new server is added first (POST /servers), then logged in.</summary>
    public string LoginServer { get => loginServer; private set { Set(ref loginServer, value); Changed(nameof(LoginTitle)); } }
    public string LoginTitle => T("login.title", LoginServer);
    public string LoginLabel { get => loginLabel; set => Set(ref loginLabel, value); }
    public string LoginUrl { get => loginUrl; private set { Set(ref loginUrl, value); Changed(nameof(HasApproval)); } }
    public bool HasApproval => LoginUrl.Length > 0;
    public string LoginStatus => loginStatus.ToString();
    private void SetLoginStatus(Message value) { loginStatus = value; Changed(nameof(LoginStatus)); }
    public string Fingerprint { get => fingerprint; private set => Set(ref fingerprint, value); }
    public string LoginPrompt => loginPrompt.ToString();
    private void SetLoginPrompt(Message value) { loginPrompt = value; Changed(nameof(LoginPrompt)); }
    public string LoginAnswer { get => loginAnswer; set => Set(ref loginAnswer, value); }
    public bool LoginQuestion { get => loginQuestion; private set => Set(ref loginQuestion, value); }
    public Bitmap? LoginQr { get => qr; private set { var previous = qr; Set(ref qr, value); previous?.Dispose(); } }

    public void Navigate(string target)
    {
        if (target is not ("tunnels" or "connections" or "folders" or "stacks" or "servers" or "remote" or "settings")) return;
        page = target;
        foreach (var name in new[] { nameof(Page), nameof(TunnelsPage), nameof(ConnectionsPage), nameof(FoldersPage), nameof(StacksPage), nameof(ServersPage), nameof(RemotePage), nameof(SettingsPage), nameof(PageTitle), nameof(PageDescription) }) Changed(name);
        if (RemotePage) _ = RefreshRemoteSafelyAsync();
        if (FoldersPage) _ = ReloadFoldersSafelyAsync();
        if (SettingsPage) RefreshCliPresence();
    }

    public async Task RunOperationAsync(Func<Task> operation)
    {
        if (Busy || disposed) return;
        Busy = true; ShowError(Message.Empty);
        try { await operation(); }
        catch (OperationCanceledException) { }
        catch (Exception ex) { ShowError(ErrorMessage(ex)); }
        finally { Busy = false; Changed(nameof(CanDisconnect)); }
    }

    /// <summary>
    /// Finds the daemon (D8) and keeps a connection to it. A daemon that is not running is a state with
    /// instructions, not an error: Desktop asks the operating system once to run its boot entry (DT-070) and
    /// retries every few seconds; it never runs the CLI.
    /// </summary>
    public async Task StartAsync()
    {
        RefreshCliPresence();
        DaemonEndpoint endpoint;
        try { endpoint = resolveEndpoint(); }
        catch (DaemonEndpointException ex)
        {
            var problem = ErrorMessage(ex);
            ShowError(problem); SetDaemonState(new("daemon.state.noEndpoint")); SetDaemonHelp(problem); OfflineReason = OfflineKind.NoEndpoint;
            return;
        }
        if (configHome.Length == 0 && !configHomeMissing) SetConfigHome(endpoint.ConfigHome);
        daemonScope = DaemonEndpoint.Scope(endpoint.ConfigHome);
        try
        {
            await AttachAsync(endpoint.Address);
            if (!triedStartingDaemon && Offline && OfflineReason == OfflineKind.NotRunning) await StartDaemonAsync();
        }
        catch (OperationCanceledException) { }
    }

    /// <summary>Connects to the daemon at <paramref name="endpoint"/>; returns after the first attempt, connected or not.</summary>
    public async Task AttachAsync(string endpoint)
    {
        await EndSessionAsync();
        endpointAddress = endpoint;
        Socket = endpoint;
        var ready = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        monitorTask = MonitorAsync(endpoint, ready, waitFirst: false);
        await ready.Task.WaitAsync(lifetime.Token);
    }

    public async Task StopDaemonAsync()
    {
        if (!Online || client is null) return;
        if (!await ConfirmAsync(T("confirm.stopDaemon"))) return;
        await client.ShutdownAsync(lifetime.Token);
        await EndSessionAsync();
        startHelp = null;
        Online = false; SetDaemonState(new("daemon.state.stopped")); SetDaemonHelp(new("daemon.help.offline")); OfflineReason = OfflineKind.NotRunning; SetIdle(new("idle.waiting"));
        tunnels = []; FilterTunnels();
        // Keep watching: a daemon started again (from the block's button, a terminal or at boot) is picked up.
        // Desktop does not start it again by itself: the user just stopped it.
        monitorTask = MonitorAsync(endpointAddress, new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously), waitFirst: true);
    }

    // Unreachable means "no daemon listens here": a missing socket or pipe, a refused or timed-out
    // connection, or a connection that dropped. Anything else is a real error worth showing.
    private static bool IsUnreachable(Exception ex) =>
        ex is HttpRequestException or IOException or System.Net.Sockets.SocketException or TimeoutException or OperationCanceledException;

    private async Task MonitorAsync(string endpoint, TaskCompletionSource ready, bool waitFirst)
    {
        var current = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token);
        session = current;
        var remotePoll = PollRemoteAsync(current.Token);
        var folderPoll = PollFoldersAsync(current.Token);
        var wait = waitFirst;
        Message? versionError = null;
        while (!current.IsCancellationRequested)
        {
            if (wait)
            {
                try { await Task.Delay(RetryDelay, current.Token); }
                catch (OperationCanceledException) { break; }
            }
            wait = true;
            RefreshCliPresence();
            var connected = false;
            try
            {
                // Repeated attempts keep the offline explanation on screen instead of flashing it.
                if (!HasDaemonHelp) SetDaemonState(new("daemon.state.connecting"));
                var nextClient = clientFactory(endpoint);
                client = nextClient;
                await nextClient.NegotiateAsync(current.Token);
                if (versionError is not null && ReferenceEquals(error, versionError)) ShowError(Message.Empty);
                versionError = null;
                var version = await nextClient.GetVersionAsync(current.Token);
                DaemonVersion = version.Version;
                VersionMismatch = !string.Equals(version.Version, AppVersion, StringComparison.Ordinal);
                await using var subscription = await nextClient.SubscribeEventsAsync(current.Token);
                startHelp = null; if (startingDaemon) SetStartingDaemon(false);
                Online = true; connected = true; Changed(nameof(CanBeginLogin)); SetDaemonState(new("daemon.state.running")); SetDaemonHelp(Message.Empty); OfflineReason = OfflineKind.None;
                await RefreshAsync();
                await ReloadFoldersSafelyAsync();
                RestartLogs();
                ready.TrySetResult();
                await foreach (var change in subscription.Events.WithCancellation(current.Token))
                {
                    if (change.Action == "stopping") { SetDaemonState(new("daemon.state.stopping")); break; }
                    await ApplyEventAsync(change);
                }
            }
            catch (OperationCanceledException) when (current.IsCancellationRequested) { break; }
            catch (DaemonVersionException ex)
            {
                versionError = ErrorMessage(ex); ShowError(versionError);
                SetDaemonState(new(ex.Problem == DaemonVersionProblem.DesktopTooOld ? "daemon.state.desktopTooOld" : "daemon.state.daemonTooOld"));
                SetDaemonHelp(versionError); OfflineReason = OfflineKind.Incompatible;
            }
            catch (Exception ex) when (IsUnreachable(ex))
            {
                // A requested start that is not listening after StartPatience did not work: say so and offer the button again.
                if (startingDaemon && DateTime.UtcNow - startRequestedAt >= StartPatience)
                {
                    startHelp = new("daemon.help.startNoAnswer");
                    SetStartingDaemon(false);
                }
                SetDaemonState(new(startingDaemon ? "daemon.state.starting" : connected ? "daemon.state.connectionLost" : "daemon.state.notRunning"));
                SetDaemonHelp(startHelp ?? new("daemon.help.offline")); OfflineReason = OfflineKind.NotRunning;
            }
            catch (Exception ex) { ShowError(ErrorMessage(ex)); SetDaemonState(new("daemon.state.connectionLost")); SetDaemonHelp(new("daemon.help.offline")); OfflineReason = OfflineKind.ConnectionLost; }
            finally
            {
                Online = false; Changed(nameof(CanBeginLogin));
                logsCancellation?.Cancel(); loginCancellation?.Cancel(); pairingCancellation?.Cancel();
                client?.Dispose(); client = null;
            }
            if (connected && daemonState.Key is "daemon.state.running" or "daemon.state.stopping")
            { SetDaemonState(new("daemon.state.stopped")); SetDaemonHelp(new("daemon.help.offline")); OfflineReason = OfflineKind.NotRunning; }
            SetIdle(new("idle.waiting"));
            ready.TrySetResult();
        }
        await remotePoll;
        await folderPoll;
        current.Dispose();
        ready.TrySetCanceled();
    }

    /// <summary>
    /// Reloads what an event says changed. Tunnel and daemon events re-list everything, rather than
    /// applying a buffered pre-snapshot event over newer state; configuration, credential and Remote
    /// events reload only their own data.
    /// </summary>
    private async Task ApplyEventAsync(DaemonEvent change)
    {
        switch (change.Type)
        {
            case "config" when change.Resource == "stacks":
                await ReloadAsync(ReloadStacksCoreAsync);
                return;
            case "config":
                await ReloadAsync(change.Resource == "connections" ? ReloadConnectionsCoreAsync : ReloadServersCoreAsync);
                // A folder's view merges the user config in (CD-091), so it changes with it.
                await ReloadFoldersSafelyAsync();
                return;
            case "credentials":
                await ReloadAsync(ReloadCredentialsCoreAsync);
                return;
            case "remote":
                await ReloadAsync(RefreshRemoteCoreAsync);
                return;
        }
        if (change.Action == "warning") ShowNotice(Message.Plain(change.Warning ?? ""));
        var before = tunnels.FirstOrDefault(t => t.Name == change.Name)?.State;
        await RefreshAsync();
        if (settings.NotificationsEnabled && change.Tunnel is { } tunnel && change.Action is "created" or "state" or "removed" && before != tunnel.State)
            notifications.Writer.TryWrite(($"Qalum · {tunnel.Name}", new TunnelRow(tunnel).StateLabel));
    }

    private async Task ReloadAsync(Func<IDaemonClient, CancellationToken, Task> reload)
    {
        var active = client;
        if (active is null) return;
        var ct = session?.Token ?? lifetime.Token;
        await refreshGate.WaitAsync(ct);
        try
        {
            if (!ReferenceEquals(active, client)) return;
            await reload(active, ct);
            foreach (var property in new[] { nameof(Summary), nameof(NoConnections), nameof(NoServers) }) Changed(property);
            StateChanged?.Invoke();
        }
        finally { refreshGate.Release(); }
    }

    private async Task ReloadConnectionsCoreAsync(IDaemonClient active, CancellationToken ct)
    {
        ApplyConnections(await active.GetConnectionsAsync(ct: ct));
        await LoadRemotePermissionsAsync(active, ct);
    }

    // Credential rows and Remote rows are listed per saved server, so they follow a server change.
    private async Task ReloadServersCoreAsync(IDaemonClient active, CancellationToken ct)
    {
        ApplyServers(await active.GetServersAsync(ct: ct));
        await ReloadCredentialsCoreAsync(active, ct);
        await RefreshRemoteCoreAsync(active, ct);
    }

    private async Task ReloadCredentialsCoreAsync(IDaemonClient active, CancellationToken ct) => ApplyCredentials(await active.GetCredentialsAsync(ct));

    private void ApplyConnections(IEnumerable<Connection> values)
    {
        var selectedName = SelectedConnection?.Name;
        Replace(Connections, values);
        SelectedConnection = Connections.FirstOrDefault(c => c.Name == selectedName) ?? Connections.FirstOrDefault();
    }

    // V6: the picker follows the default server. A server picked by hand is kept only until the default
    // changes (from Desktop, the CLI or a config event); it never changes the default itself.
    private void ApplyServers(IEnumerable<ServerInfo> values)
    {
        var selectedName = SelectedServer?.Name;
        var previousDefault = defaultServerName;
        Replace(Servers, values);
        defaultServerName = DefaultServer?.Name;
        var kept = previousDefault == defaultServerName ? Servers.FirstOrDefault(s => s.Name == selectedName) : null;
        SelectedServer = kept ?? DefaultServer ?? Servers.FirstOrDefault();
        Changed(nameof(DefaultServer));
    }

    private void ApplyCredentials(IEnumerable<CredentialInfo> values)
    {
        var credentialName = SelectedCredential?.Server;
        Replace(Credentials, values.Select(c => new CredentialRow(c, Servers.Any(s => s.Name == c.Server && s.Current == true))));
        SelectedCredential = Credentials.FirstOrDefault(c => c.Server == credentialName) ?? Credentials.FirstOrDefault();
        Changed(nameof(NoCredentials));
    }

    public async Task RefreshAsync()
    {
        var active = client;
        if (active is null) return;
        var ct = session?.Token ?? lifetime.Token;
        await refreshGate.WaitAsync(ct);
        try
        {
            var infoTask = active.GetInfoAsync(ct);
            var tunnelsTask = active.GetTunnelsAsync(ct);
            var connectionsTask = active.GetConnectionsAsync(ct: ct);
            var serversTask = active.GetServersAsync(ct: ct);
            var credentialsTask = active.GetCredentialsAsync(ct);
            await Task.WhenAll(infoTask, tunnelsTask, connectionsTask, serversTask, credentialsTask);
            if (!ReferenceEquals(active, client)) return;
            var info = await infoTask;
            SetIdle(info.IdlePaused switch
            {
                "subscribers" => new("idle.paused.subscribers"),
                "tunnels" => new("idle.paused.tunnels"),
                "remote" => new("idle.paused.remote"),
                _ => new("idle.countdown", Math.Max(0, info.IdleInMs) / 1000)
            });
            Socket = info.Socket;
            if (string.IsNullOrWhiteSpace(info.ConfigHome)) SetConfigHome("", missing: true); else SetConfigHome(info.ConfigHome);
            DaemonPid = info.Pid;
            tunnels = await tunnelsTask;
            FilterTunnels();
            ApplyConnections(await connectionsTask);
            ApplyServers(await serversTask);
            ApplyCredentials(await credentialsTask);
            await RefreshRemoteCoreAsync(active, ct);
            // A stack's connections follow its tunnels, so the stacks are listed again with them.
            await ReloadStacksCoreAsync(active, ct);
            foreach (var property in new[] { nameof(Summary), nameof(NoConnections), nameof(NoServers) }) Changed(property);
            StateChanged?.Invoke();
        }
        finally { refreshGate.Release(); }
    }

    private static void Replace<T>(ObservableCollection<T> target, IEnumerable<T> values) { target.Clear(); foreach (var value in values) target.Add(value); }
    private void FilterTunnels()
    {
        var selectedName = SelectedTunnel?.Name;
        // Tunnels of no stack first, in the daemon's order; then each stack's together, by stack (TunnelInfo.stack).
        string? group = null;
        var visible = tunnels
            .Where(t => string.Join(' ', t.Name, t.Server, t.Public, t.LocalHost, t.Stack).Contains(Search, StringComparison.OrdinalIgnoreCase))
            .OrderBy(t => string.IsNullOrEmpty(t.Stack) ? 0 : 1).ThenBy(t => t.Stack ?? "", StringComparer.Ordinal)
            .Select(t =>
            {
                var stack = string.IsNullOrEmpty(t.Stack) ? null : t.Stack;
                var starts = stack is not null && stack != group;
                group = stack;
                return new TunnelRow(t) { StartsGroup = starts };
            }).ToArray();
        // Clearing ItemsSource briefly clears ListBox selection; preserve it
        // until the full list has been replaced to avoid restarting logs.
        updatingTunnels = true;
        try { Replace(VisibleTunnels, visible); }
        finally { updatingTunnels = false; }
        SelectedTunnel = visible.FirstOrDefault(t => t.Name == selectedName) ?? visible.FirstOrDefault();
        foreach (var property in new[] { nameof(NoTunnels), nameof(EmptyTitle), nameof(EmptyDescription), nameof(Summary) }) Changed(property);
        // A folder's connection rows say whether they run (▶ or ■), from the same tunnels.
        foreach (var folder in Folders) folder.ApplyTunnels(tunnels);
        SyncEditorTunnelState();
    }

    public Task ConnectAsync(Connection? connection) => ConnectAsync(connection, SelectedServer);
    public async Task ConnectAsync(Connection? connection, ServerInfo? server)
    {
        if (connection is null) { Navigate("connections"); return; }
        var active = Daemon();
        await active.ConnectAsync(connection.Name, server?.Name, ct: lifetime.Token);
        await RefreshAsync(); Navigate("tunnels");
        SelectedTunnel = VisibleTunnels.FirstOrDefault(t => t.Name == connection.Name);
        ShowNotice(new("notice.connected", connection.Name));
    }
    public async Task DisconnectAsync(TunnelRow? tunnel)
    {
        if (tunnel is null || client is null) return;
        await client.DisconnectAsync(tunnel.Name, lifetime.Token);
        await RefreshAsync(); ShowNotice(new("notice.stopped", tunnel.Name));
    }
    public Task OpenConsoleAsync(ServerInfo? server)
    {
        if (server is null) { Navigate("servers"); return Task.CompletedTask; }
        platform.OpenBrowser(new Uri(new Uri(server.Host.TrimEnd('/') + "/"), "console/").AbsoluteUri);
        return Task.CompletedTask;
    }
    public async Task OpenInspectorAsync()
    {
        var web = await Daemon().CreateInspectorSessionAsync(Text.Current.Language, lifetime.Token);
        if (string.IsNullOrWhiteSpace(web.Login)) throw new DesktopException(new("error.noInspectorLink"));
        platform.OpenBrowser(web.Login);
        ShowNotice(new("notice.inspector"));
    }
    public void OpenPublicUrl() { if (SelectedTunnel?.Info.Public is { Length: > 0 } url) platform.OpenBrowser(url); }

    private void RestartLogs()
    {
        logsCancellation?.Cancel(); logsCancellation?.Dispose(); logsCancellation = null;
        if (logTunnelName != SelectedTunnel?.Name)
        {
            logTunnelName = SelectedTunnel?.Name;
            logBuffer.Clear(); logCharacters = 0; logsDirty = false;
            SetLogs(new(SelectedTunnel is null ? "logs.pick" : "logs.paused"));
        }
        if (!FollowLogs) return;
        logBuffer.Clear(); logCharacters = 0; logsDirty = false;
        if (SelectedTunnel is null) { SetLogs(new("logs.pick")); return; }
        if (client is null || !Online) { SetLogs(new("logs.notConnected")); return; }
        SetLogs(new("logs.waiting"));
        var cancellation = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token, session?.Token ?? lifetime.Token);
        logsCancellation = cancellation;
        _ = ReceiveLogsAsync(client, SelectedTunnel.Name, cancellation.Token);
    }
    private async Task ReceiveLogsAsync(IDaemonClient active, string name, CancellationToken ct)
    {
        using var flushCancellation = CancellationTokenSource.CreateLinkedTokenSource(ct);
        var flush = FlushLogsAsync(flushCancellation.Token);
        try
        {
            await foreach (var line in active.FollowLogsAsync(name, ct))
            {
                if (ct.IsCancellationRequested) break;
                var text = $"{line.Ts.ToLocalTime():HH:mm:ss.fff}  {line.Text}";
                logBuffer.Enqueue(text); logCharacters += text.Length;
                while (logBuffer.Count > 1 && (logBuffer.Count > 1000 || logCharacters > 524288)) logCharacters -= logBuffer.Dequeue().Length;
                logsDirty = true;
            }
        }
        catch (OperationCanceledException) { }
        catch (Exception ex) { if (!ct.IsCancellationRequested) { if (logsDirty) PublishLogs(); SetLogs(new("logs.withError", logs, ErrorMessage(ex))); } }
        finally
        {
            if (!ct.IsCancellationRequested && logsDirty) PublishLogs();
            flushCancellation.Cancel(); await flush;
        }
    }
    private void PublishLogs() { SetLogs(Message.Plain(string.Join(Environment.NewLine, logBuffer))); logsDirty = false; }
    private async Task FlushLogsAsync(CancellationToken ct)
    {
        try { while (!ct.IsCancellationRequested) { await Task.Delay(100, ct); if (logsDirty) PublishLogs(); } }
        catch (OperationCanceledException) { }
    }

    /// <summary>Opens the login window for a saved server. A server that is not saved yet is added first, from "＋ 新增伺服器".</summary>
    public void ShowLogin(ServerInfo server) => ShowLogin(server, byAddress: false);

    /// <param name="byAddress">
    /// The server is not in the user config (a local config's or a stack file's, CD-092): the login names its address
    /// and the name to save it under, and the daemon saves it in the user config once logged in.
    /// </param>
    private void ShowLogin(ServerInfo server, bool byAddress)
    {
        if (LoginRunning) { LoginOpen = true; return; }
        loginAddress = byAddress ? server.Host : null;
        LoginServer = server.Name; SetLoginStatus(Message.Empty); LoginUrl = ""; Fingerprint = "";
        LoginAnswer = ""; LoginQuestion = false; LoginQr = null; LoginNewKey = false; LoginOpen = true;
    }
    /// <summary>
    /// `POST /logins` for the saved server <see cref="LoginServer"/>. The request names the server and
    /// never a new name: the daemon refuses a name for a server that is already saved (as `qalum
    /// login --name` does), and asks for one only for an address that is not saved.
    /// </summary>
    public async Task BeginLoginAsync()
    {
        if (LoginRunning) return;
        if (string.IsNullOrWhiteSpace(LoginServer)) { SetLoginStatus(new("login.pickServer")); return; }
        var active = client;
        if (active is null) { SetLoginStatus(new("error.notConnected")); return; }
        LoginRunning = true; SetLoginStatus(new("login.starting"));
        LoginQuestion = false; LoginUrl = ""; LoginQr = null;
        var cancellation = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token, session?.Token ?? lifetime.Token);
        loginCancellation = cancellation;
        try
        {
            // The daemon words its own login messages in the language asked for (it speaks the CLI's three).
            var request = loginAddress is { } address
                ? new LoginRequest { Server = address, Name = LoginServer.Trim() }
                : new LoginRequest { Server = LoginServer.Trim() };
            await foreach (var message in active.LoginAsync(request with { Label = LoginLabel.Trim(), NewKey = LoginNewKey, Lang = Text.Current.Language, TimeoutSeconds = 600 }, cancellation.Token))
            {
                switch (message.Type)
                {
                    case "started": loginId = message.Id ?? ""; break;
                    case "message": SetLoginStatus(Message.Plain(message.Text ?? "")); break;
                    case "approve":
                        LoginUrl = message.Url ?? ""; Fingerprint = message.Fingerprint ?? "";
                        SetLoginStatus(new("login.approve", message.ExpiresInSeconds ?? 0));
                        if (LoginUrl.Length > 0)
                        {
                            using var data = QRCodeGenerator.GenerateQrCode(LoginUrl, QRCodeGenerator.ECCLevel.Q);
                            using var png = new PngByteQRCode(data);
                            using var stream = new MemoryStream(png.GetGraphic(6));
                            LoginQr = new Bitmap(stream);
                        }
                        break;
                    case "question":
                        loginQuestionGeneration++;
                        SetLoginPrompt(new(message.Question == "name" ? "login.askName" : "login.askCode"));
                        LoginAnswer = message.Default ?? ""; LoginQuestion = true; break;
                    case "done": SetLoginStatus(new("login.done", message.Server)); LoginQuestion = false; ShowNotice(loginStatus); await RefreshAsync(); break;
                    case "error": SetLoginStatus(new("login.failed", message.Error)); LoginQuestion = false; break;
                }
            }
        }
        catch (OperationCanceledException) { SetLoginStatus(new("login.cancelled")); }
        catch (Exception ex) { SetLoginStatus(ErrorMessage(ex)); }
        finally { LoginRunning = false; LoginQuestion = false; loginId = ""; loginCancellation = null; cancellation.Dispose(); }
    }
    public async Task AnswerLoginAsync()
    {
        if (client is null || loginId.Length == 0 || !LoginQuestion) return;
        var answer = LoginAnswer;
        var generation = loginQuestionGeneration;
        LoginQuestion = false; LoginAnswer = ""; SetLoginStatus(new("login.verifying"));
        try { await client.AnswerLoginAsync(loginId, answer, lifetime.Token); }
        catch (Exception ex)
        {
            if (generation == loginQuestionGeneration && LoginRunning) { LoginQuestion = true; LoginAnswer = answer; }
            SetLoginStatus(ErrorMessage(ex));
            throw;
        }
    }

    private async Task PollRemoteAsync(CancellationToken ct)
    {
        try { while (!ct.IsCancellationRequested) { await Task.Delay(TimeSpan.FromSeconds(3), ct); if (RemotePage && Online) await RefreshRemoteSafelyAsync(); } }
        catch (OperationCanceledException) { }
    }
    private async Task RefreshRemoteSafelyAsync()
    {
        if (client is null || !Online) return;
        try
        {
            var ct = session?.Token ?? lifetime.Token;
            await refreshGate.WaitAsync(ct);
            try { if (client is { } active) await RefreshRemoteCoreAsync(active, ct); }
            finally { refreshGate.Release(); }
        }
        catch (OperationCanceledException) { }
        catch (Exception ex) { ShowError(ErrorMessage(ex)); }
    }
    private async Task RefreshRemoteCoreAsync(IDaemonClient active, CancellationToken ct)
    {
        var statuses = await active.GetRemoteAsync(ct);
        var serverName = SelectedRemote?.Server;
        var rows = Servers.Select(server => new RemoteRow(server, statuses.FirstOrDefault(s => s.Server == server.Name),
            (row, on) => _ = SwitchAsync(() => SetRemoteAsync(row, on), row.Sync),
            (row, on) => _ = SwitchAsync(() => SetRemoteManageAsync(row, on), row.Sync))).ToArray();
        // As with tunnels, preserve the selected identity across a snapshot.
        updatingRemote = true;
        try { Replace(RemoteServers, rows); }
        finally { updatingRemote = false; }
        selectedRemote = rows.FirstOrDefault(r => r.Server == serverName) ?? rows.FirstOrDefault();
        Changed(nameof(SelectedRemote)); Changed(nameof(HasRemoteSelection));
        Changed(nameof(NoRemoteServers));
        await LoadRemotePermissionsAsync(active, ct);
    }
    private async Task LoadRemotePermissionsSafelyAsync()
    {
        if (client is null || !Online) return;
        try { await LoadRemotePermissionsAsync(client, session?.Token ?? lifetime.Token); }
        catch (OperationCanceledException) { }
        catch (Exception ex) { ShowError(ErrorMessage(ex)); }
    }
    private async Task LoadRemotePermissionsAsync(IDaemonClient active, CancellationToken ct)
    {
        var name = SelectedRemote?.Server;
        if (name is null) { RemotePermissions.Clear(); Changed(nameof(NoRemotePermissions)); return; }
        var permissions = await active.GetRemoteConnectionsAsync(name, ct);
        if (SelectedRemote?.Server != name || !ReferenceEquals(active, client)) return;
        Replace(RemotePermissions, permissions.Select(p => new RemotePermissionRow(name, p, (row, on) => _ = SwitchAsync(() => SetPermissionAsync(row, on), row.Sync))));
        Changed(nameof(NoRemotePermissions));
    }
    /// <summary>
    /// A Remote page switch was flipped (V9): the change runs as one operation, and a switch whose change was
    /// cancelled, refused by the daemon (the reason goes to <see cref="Error"/>) or skipped while busy goes back.
    /// </summary>
    private async Task SwitchAsync(Func<Task<bool>> change, Action revert)
    {
        // Leave the binding's write to the switch's source before the confirmation (or the revert) runs.
        await Task.Yield();
        var done = false;
        await RunOperationAsync(async () => done = await change());
        if (!done) revert();
    }
    /// <summary>Turns a server's Remote on or off after the confirmation; false when nothing was changed.</summary>
    public async Task<bool> SetRemoteAsync(RemoteRow? row, bool enabled)
    {
        if (row is null || client is null) return false;
        var question = enabled ? T("confirm.remoteOn", row.Server) : T("confirm.remoteOff", row.Server);
        if (!await ConfirmAsync(question)) return false;
        // Changing one switch never changes the other: a known management switch is sent as it is.
        var answer = row.ManageConnections is { } manage
            ? await client.SetRemoteManageConnectionsAsync(row.Server, enabled, manage, lifetime.Token)
            : await client.SetRemoteAsync(row.Server, enabled, lifetime.Token);
        row.Apply(answer);
        await RefreshAsync();
        ShowNotice(new(enabled ? "notice.remoteOn" : "notice.remoteOff", row.Server));
        return true;
    }
    /// <summary>The device-side switch (A3) for whether a server may create, change and delete user connections here.</summary>
    public async Task<bool> SetRemoteManageAsync(RemoteRow? row, bool manage)
    {
        if (row is null || client is null || !row.HasManageSwitch || row.ManageConnections == manage) return false;
        var question = manage ? T("confirm.manageOn", row.Server) : T("confirm.manageOff", row.Server);
        if (!await ConfirmAsync(question)) return false;
        row.Apply(await client.SetRemoteManageConnectionsAsync(row.Server, row.Enabled, manage, lifetime.Token));
        await ReloadAsync(RefreshRemoteCoreAsync);
        ShowNotice(new(manage ? "notice.manageOn" : "notice.manageOff", row.Server));
        return true;
    }
    /// <summary>
    /// Allows or excludes one user connection for the server its row belongs to. Excluding asks first; a connection
    /// the server cannot operate cannot be allowed.
    /// </summary>
    public async Task<bool> SetPermissionAsync(RemotePermissionRow? permission, bool allowed)
    {
        if (permission is null || client is null || permission.Allowed == allowed || (allowed && !permission.CanChange)) return false;
        if (!allowed && !await ConfirmAsync(T("confirm.disallow", permission.Server, permission.Name))) return false;
        var active = client;
        permission.Apply(await active.SetRemoteConnectionAsync(permission.Server, permission.Name, allowed, lifetime.Token));
        await LoadRemotePermissionsAsync(active, lifetime.Token);
        return true;
    }
    public async Task PairRemoteAsync(RemoteRow? row)
    {
        if (PairingRunning) { PairingOpen = true; return; }
        if (row is null || client is null) return;
        var active = client;
        PairingServer = row.Server; SetPairingStatus(new("pairing.starting")); PairingUrl = ""; PairingCode = ""; PairingQr = null;
        PairingOpen = true; PairingRunning = true;
        var cancellation = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token, session?.Token ?? lifetime.Token);
        pairingCancellation = cancellation;
        try
        {
            await foreach (var update in active.PairRemoteAsync(row.Server, cancellation.Token))
            {
                if (update.Type == "approve")
                {
                    PairingUrl = update.Url ?? ""; PairingCode = update.Code ?? "";
                    SetPairingStatus(new("pairing.approve"));
                    if (PairingUrl.Length > 0)
                    {
                        using var data = QRCodeGenerator.GenerateQrCode(PairingUrl, QRCodeGenerator.ECCLevel.Q);
                        using var png = new PngByteQRCode(data);
                        using var stream = new MemoryStream(png.GetGraphic(6)); PairingQr = new Bitmap(stream);
                    }
                }
                else if (update.Type == "done") { SetPairingStatus(new("pairing.done")); await RefreshAsync(); }
                else if (update.Type == "error") SetPairingStatus(new("pairing.failed", update.Error));
            }
        }
        catch (OperationCanceledException) { SetPairingStatus(new("pairing.cancelled")); }
        catch (Exception ex) { SetPairingStatus(ErrorMessage(ex)); }
        finally { PairingRunning = false; pairingCancellation = null; cancellation.Dispose(); }
    }
    public void CancelPairing() { pairingCancellation?.Cancel(); PairingOpen = false; }

    // --- The installed CLI: only whether it exists (D9). Desktop never runs it. ---

    public void RefreshCliPresence()
    {
        string? found;
        try { found = locateCli(); }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or System.Security.SecurityException) { found = null; }
        if (found == cliPath) return;
        cliPath = found;
        Changed(nameof(CliPath)); Changed(nameof(CliMissing));
    }

    /// <summary>The daemon's own checks (`GET /diagnostics`, the shape of `qalum doctor --json`).</summary>
    public async Task RunDiagnosticsAsync()
    {
        var results = await Daemon().GetDiagnosticsAsync(lifetime.Token);
        Replace(DiagnosticResults, results);
        Changed(nameof(HasDiagnosticResults));
        var failed = DiagnosticResults.Count(r => r.Status == "fail");
        ShowNotice(failed == 0 ? new("notice.diagnosticsOk") : new("notice.diagnosticsFailed", failed));
    }

    // --- Saved connections and servers: the user config, through the daemon (CLI --global) ---

    private IDaemonClient Daemon() => client ?? throw new DesktopException(new("error.notConnected"));
    /// <summary>Opens the editor filled from `GET /connections/{name}`, so restart and inspect limits round-trip.</summary>
    public async Task EditConnectionAsync(Connection? connection)
    {
        if (connection is null) return;
        var saved = await Daemon().GetConnectionAsync(connection.Name, ct: lifetime.Token);
        ConnectionEditor = new ConnectionEditorViewModel(saved) { TunnelRunning = TunnelLive(saved.Name) };
    }
    private ServerInfo? ServerOf(object? parameter) => parameter switch
    {
        ServerInfo server => server,
        CredentialRow row => Servers.FirstOrDefault(s => s.Name == row.Server) ?? row.ServerEntry,
        _ => SelectedCredential is { } selected ? Servers.FirstOrDefault(s => s.Name == selected.Server) ?? selected.ServerEntry : null
    };
    public async Task SaveConnectionAsync()
    {
        if (ConnectionEditor is not { Saving: false } editor) return;
        if (editor.ToRequest() is not { } request) return;
        editor.Saving = true;
        string? renamedFrom = null;
        try
        {
            var active = Daemon();
            // A changed name is renamed first (`config connection rename`, in the config the form writes); the other
            // settings are then replaced under the new name. A refused rename leaves everything as it was and the form open.
            if (editor.NewName is { } newName)
            {
                var from = editor.OriginalName!;
                await active.RenameConnectionAsync(from, newName, editor.Target, lifetime.Token);
                editor.Renamed(newName);
                renamedFrom = from;
            }
            var saved = editor.IsNew
                ? await active.AddConnectionAsync(request, editor.Target, lifetime.Token)
                : await active.UpdateConnectionAsync(editor.OriginalName!, request, editor.Target, lifetime.Token);
            ConnectionEditor = null;
            await RefreshAsync();
            if (editor.Target is not null) await ReloadFoldersSafelyAsync();
            SelectedConnection = Connections.FirstOrDefault(c => c.Name == saved.Name) ?? SelectedConnection;
            ShowNotice(editor.IsNew ? new("notice.connectionAdded", saved.Name)
                : renamedFrom is not null ? new("notice.connectionRenamed", renamedFrom, saved.Name)
                : new("notice.connectionUpdated", saved.Name));
        }
        catch (Exception ex) when (renamedFrom is not null && ReferenceEquals(ConnectionEditor, editor))
        {
            // The rename is saved; only the other settings are not. The form now edits the renamed connection.
            editor.Say(new("connectionEditor.renamedOnly", editor.OriginalName, ErrorMessage(ex)));
            try { await RefreshAsync(); if (editor.Target is not null) await ReloadFoldersSafelyAsync(); }
            catch (Exception refresh) { ShowError(ErrorMessage(refresh)); }
        }
        catch (Exception ex) { editor.Say(ErrorMessage(ex)); }
        finally { editor.Saving = false; }
    }

    private bool TunnelLive(string? name) => name is not null && tunnels.Any(t => t.Name == name && new TunnelRow(t).CanDisconnect);
    private void SyncEditorTunnelState()
    {
        if (ConnectionEditor is { IsNew: false } editor) editor.TunnelRunning = TunnelLive(editor.OriginalName);
    }
    public async Task DeleteConnectionAsync(Connection? connection)
    {
        if (connection is null) return;
        var active = Daemon();
        if (!await ConfirmAsync(T("confirm.deleteConnection", connection.Name))) return;
        await active.RemoveConnectionAsync(connection.Name, ct: lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.connectionDeleted", connection.Name));
    }
    public async Task SaveServerAsync()
    {
        if (ServerEditor is not { Saving: false } editor) return;
        if (!editor.Validate()) return;
        editor.Saving = true;
        try
        {
            var active = Daemon();
            var saved = editor.IsNew
                ? await active.AddServerAsync(editor.Name.Trim(), editor.Host.Trim(), editor.Target, lifetime.Token)
                : await active.UpdateServerAsync(editor.OriginalName!, editor.Host.Trim(), editor.Target, lifetime.Token);
            ServerEditor = null;
            await RefreshAsync();
            if (editor.Target is not null) await ReloadFoldersSafelyAsync();
            SelectedCredential = Credentials.FirstOrDefault(c => c.Server == saved.Name) ?? SelectedCredential;
            var loginNow = editor.IsNew && editor.LoginAfterSave;
            ShowNotice(!editor.IsNew ? new("notice.serverUpdated", saved.Name) : loginNow ? new("notice.serverAddedLogin", saved.Name) : new("notice.serverAdded", saved.Name));
            // "新增後立即登入": the login of a saved server, as the row's "登入" starts it.
            if (loginNow && !LoginRunning) { ShowLogin(saved); _ = BeginLoginAsync(); }
        }
        catch (Exception ex) { editor.Say(ErrorMessage(ex)); }
        finally { editor.Saving = false; }
    }
    public async Task DeleteServerAsync(ServerInfo? server)
    {
        if (server is null) return;
        var active = Daemon();
        if (!await ConfirmAsync(T("confirm.removeServer", server.Name))) return;
        await active.RemoveServerAsync(server.Name, ct: lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.serverRemoved", server.Name));
    }
    public async Task UseServerAsync(ServerInfo? server)
    {
        if (server is null) return;
        await Daemon().UseServerAsync(server.Name, ct: lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.defaultServer", server.Name));
    }
    public async Task DisconnectAllAsync()
    {
        var active = Daemon();
        if (!tunnels.Any(t => new TunnelRow(t).CanDisconnect)) return;
        if (!await ConfirmAsync(T("confirm.stopAll"))) return;
        await active.DisconnectAllAsync(lifetime.Token);
        await RefreshAsync();
        ShowNotice(new("notice.stoppedAll"));
    }

    public async Task LogoutAsync(CredentialRow? row)
    {
        if (row is null || !row.Stored || client is null) return;
        if (!await ConfirmAsync(T("confirm.logout", row.Server))) return;
        var result = await client.LogoutAsync(row.Server, lifetime.Token);
        await RefreshAsync();
        ShowNotice(result.Warning is { Length: > 0 } ? new("notice.logoutUnconfirmed")
            : result.Revoked ? new("notice.logoutRevoked", row.Server)
            : result.Removed ? new("notice.logoutRemoved", row.Server)
            : new("notice.logoutNothing", row.Server));
    }
    public async Task CancelLoginAsync()
    {
        var id = loginId;
        var active = client;
        loginCancellation?.Cancel();
        LoginOpen = false;
        try
        {
            if (id.Length > 0 && active != null)
            {
                using var timeout = CancellationTokenSource.CreateLinkedTokenSource(lifetime.Token);
                timeout.CancelAfter(TimeSpan.FromSeconds(5));
                await active.CancelLoginAsync(id, timeout.Token);
            }
        }
        catch (OperationCanceledException) { }
        catch (DaemonApiException ex) when (ex.ErrorCode == "no_such_login") { }
        catch (Exception ex) { SetLoginStatus(ErrorMessage(ex)); }
    }

    private void SaveSettings() { try { settingsStore.Save(settings); } catch (Exception ex) { ShowError(new("error.saveSettings", ex.Message)); } }
    private async Task ProcessNotificationsAsync()
    {
        try
        {
            await foreach (var notification in notifications.Reader.ReadAllAsync(lifetime.Token))
            {
                if (!settings.NotificationsEnabled) continue;
                try { await platform.NotifyAsync(notification.Title, notification.Body, lifetime.Token); }
                catch (OperationCanceledException) when (lifetime.IsCancellationRequested) { break; }
                catch (Exception ex) { ShowNotice(new("notice.notificationFailed", ex.Message)); }
            }
        }
        catch (OperationCanceledException) { }
    }

    /// <summary>An error as the user reads it, in the current language.</summary>
    public static string UserError(Exception ex) => ErrorMessage(ex).ToString();

    /// <summary>
    /// An error as a message: Desktop's wording of the daemon's error codes and of what the API client reports,
    /// otherwise the daemon's or the system's own words (they are not Desktop's to translate).
    /// </summary>
    public static Message ErrorMessage(Exception ex) => ex switch
    {
        DesktopException desktop => desktop.Text,
        DaemonApiException api => api.ErrorCode switch
        {
            "no_credential" or "not_logged_in" => new("error.notLoggedIn"),
            "already_running" => new("error.alreadyRunning"),
            "connection_not_found" => new("error.connectionNotFound"),
            "server_not_found" => new("error.serverNotFound"),
            "not_found" => new("error.unsupported"),
            "credential_busy" => new("error.credentialBusy"),
            "not_paired" => new("error.notPaired"),
            "connection_exists" => new("error.connectionExists"),
            "tunnel_running" => new("error.tunnelRunning"),
            "bad_request" => new("error.badRequest", api.Message),
            "local_config_not_found" => new("error.localConfigNotFound", api.Message),
            "local_config_exists" => new("error.localConfigExists", api.Message),
            "auto_port_ambiguous" => new("error.autoPortAmbiguous", api.Message),
            "local_port_not_listening" => new("error.localPortNotListening", api.Message),
            "stack_not_found" => new("error.stackNotFound"),
            "stack_exists" => new("error.stackExists", api.Message),
            "stack_invalid" => new("error.stackInvalid", api.Message),
            "stack_file_not_found" => new("error.stackFileNotFound", api.Message),
            "stack_name_changed" => new("error.stackNameChanged", api.Message),
            { Length: > 0 } code => new("error.withCode", api.Message, code),
            _ => Message.Plain(api.Message)
        },
        DaemonVersionException version => version.Problem switch
        {
            DaemonVersionProblem.DaemonTooOld => new("error.daemonTooOld", version.Lowest, version.Highest, version.Required ?? DaemonClient.RequiredApiVersion),
            DaemonVersionProblem.DesktopTooOld => new("error.desktopTooOld", version.Lowest, version.Highest, version.Required ?? DaemonClient.RequiredApiVersion),
            _ => new("error.versionInvalid", version.Required ?? DaemonClient.RequiredApiVersion)
        },
        DaemonEndpointException endpoint => endpoint.Problem switch
        {
            DaemonEndpointProblem.SocketPathTooLong => new("error.socketTooLong", [.. endpoint.Details, DaemonEndpoint.ConfigHomeVariable]),
            DaemonEndpointProblem.NoUserHome => new("error.noUserHome", endpoint.Details.FirstOrDefault(), DaemonEndpoint.ConfigHomeVariable),
            _ => new("error.configHomeRelative", DaemonEndpoint.ConfigHomeVariable, endpoint.Details.FirstOrDefault())
        },
        _ => Message.Plain(ex.Message)
    };

    private async Task EndSessionAsync()
    {
        session?.Cancel(); logsCancellation?.Cancel(); loginCancellation?.Cancel(); pairingCancellation?.Cancel();
        if (monitorTask is { } task) { try { await task; } catch (OperationCanceledException) { } }
        monitorTask = null; session = null; Online = false;
    }
    public async ValueTask DisposeAsync()
    {
        if (disposed) return; disposed = true;
        Text.Current.LanguageChanged -= Relocalize;
        lifetime.Cancel(); await EndSessionAsync();
        notifications.Writer.TryComplete(); await notificationTask;
        LoginQr = null; PairingQr = null; logsCancellation?.Dispose(); lifetime.Dispose();
    }
}
