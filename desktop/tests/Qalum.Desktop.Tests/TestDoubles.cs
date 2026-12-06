using System.Runtime.CompilerServices;
using System.Threading.Channels;
using Qalum.Api;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop.Tests;

internal sealed class TestPlatform : IDesktopPlatform
{
    public bool AutoStart { get; set; }
    public Exception? AutoStartError { get; set; }
    public List<string> BrowserUrls { get; } = [];
    public List<(string Title, string Body)> Notifications { get; } = [];
    public void OpenBrowser(string url) => BrowserUrls.Add(url);
    public List<string> Revealed { get; } = [];
    public void RevealInFileManager(string file) => Revealed.Add(file);
    public Task NotifyAsync(string title, string body, CancellationToken ct = default)
    {
        Notifications.Add((title, body));
        return Task.CompletedTask;
    }
    /// <summary>What a request to run the daemon's boot entry answers; by default there is none registered.</summary>
    public DaemonStartResult DaemonStart { get; set; } = new(DaemonStartOutcome.NotRegistered);
    /// <summary>Runs when the entry is "run" (for example, to make the fake daemon answer from then on).</summary>
    public Action? OnDaemonStart { get; set; }
    public List<string> DaemonStarts { get; } = [];
    public Task<DaemonStartResult> StartDaemonAsync(string scope, CancellationToken ct = default)
    {
        DaemonStarts.Add(scope);
        if (DaemonStart.Outcome == DaemonStartOutcome.Requested) OnDaemonStart?.Invoke();
        return Task.FromResult(DaemonStart);
    }
    public bool GetAutoStart() => AutoStart;
    public void SetAutoStart(bool enabled)
    {
        if (AutoStartError is { } error) throw error;
        AutoStart = enabled;
    }
}

/// <summary>A local config the fake daemon holds: its root, its servers and connections, and its currentServer.</summary>
internal sealed class FakeLocalConfig(string root)
{
    public string Root { get; } = root;
    public string File => Path.Combine(Root, ".qalum", "config");
    public List<ServerInfo> Servers { get; } = [];
    public List<Connection> Connections { get; } = [];
    public string? CurrentServer { get; set; }
}

internal sealed class TestWorkspace : IAsyncDisposable
{
    public string DirectoryPath { get; } = Path.Combine(Path.GetTempPath(), "qalum-desktop-ui-test-" + Guid.NewGuid().ToString("N"));
    public SettingsStore Store { get; }
    public TestPlatform Platform { get; } = new();
    public TestDaemon Api { get; } = new();
    public MainViewModel ViewModel { get; }
    /// <summary>The CLI path the presence check reports (null: not installed). Desktop never runs it.</summary>
    public string? InstalledCli { get; set; } = Path.Combine(Path.GetTempPath(), "qalum-test-installed", "qalum");
    public List<string> Endpoints { get; } = [];
    public TestWorkspace(Func<DaemonEndpoint>? resolveEndpoint = null)
    {
        Directory.CreateDirectory(DirectoryPath);
        Store = new SettingsStore(DirectoryPath);
        ViewModel = new MainViewModel(Platform, Store, clientFactory: endpoint => { Endpoints.Add(endpoint); return Api; },
            locateCli: () => InstalledCli, resolveEndpoint: resolveEndpoint ?? (() => new DaemonEndpoint("fake-endpoint", "/fake/.qalum")));
    }
    public async ValueTask DisposeAsync()
    {
        await ViewModel.DisposeAsync();
        Directory.Delete(DirectoryPath, recursive: true);
    }
}

internal sealed class TestDaemon : IDaemonClient
{
    private readonly DaemonClient eventTransport;
    /// <summary>Lines written here reach the view model's event subscription, as /events NDJSON.</summary>
    public Channel<string> Events { get; } = Channel.CreateUnbounded<string>();
    /// <summary>Thrown by NegotiateAsync while set: how an unreachable or incompatible daemon looks.</summary>
    public Exception? NegotiateError { get; set; }
    public int NegotiateCount { get; private set; }
    public Dictionary<string, int> Calls { get; } = [];
    public List<DiagnosticResult> Diagnostics { get; set; } = [];
    public List<(string Server, bool Enabled, bool Manage)> ManageSwitches { get; } = [];
    public TestDaemon() => eventTransport = new(new EventHandler(Events.Reader));
    private void Count(string name) => Calls[name] = Calls.GetValueOrDefault(name) + 1;
    public void SendEvent(string json) => Events.Writer.TryWrite(json + "\n");
    public List<TunnelInfo> Tunnels { get; set; } = [];
    public List<Connection> Connections { get; set; } = [];
    public List<ServerInfo> Servers { get; set; } = [];
    public Channel<LoginEvent> LoginMessages { get; } = Channel.CreateUnbounded<LoginEvent>();
    public List<(string Id, string Answer)> Answers { get; } = [];
    public List<string> CancelledLogins { get; } = [];
    public List<(string Name, string? Server)> Connects { get; } = [];
    public List<string> Disconnects { get; } = [];
    public List<string> LogSubscriptions { get; } = [];
    public List<RemoteStatus> RemoteStatuses { get; set; } = [];
    public Dictionary<string, List<RemoteConnectionPermission>> RemotePermissions { get; } = [];
    public List<(string Server, bool Enabled)> RemoteSwitches { get; } = [];
    /// <summary>When set, every Remote change (`PUT /remote/…`) fails with it and changes nothing.</summary>
    public Exception? RemoteError { get; set; }
    public List<(string Server, string Name, bool Allowed)> PermissionChanges { get; } = [];
    public List<CredentialInfo> Credentials { get; set; } = [];
    public List<string> Logouts { get; } = [];
    public CredentialLogoutResult? LogoutResult { get; set; }
    public Channel<RemotePairingEvent>? PairingMessages { get; set; }
    public TaskCompletionSource PairingStarted { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
    public bool PairingWasCancelled { get; private set; }
    public int ShutdownCount { get; private set; }
    public bool Disposed { get; private set; }
    public string BuildVersion { get; set; } = "v0.8.0-dev";
    public string? ConfigHome { get; set; } = Path.Combine(Path.GetTempPath(), "qalum-fake-config");
    public TaskCompletionSource LoginStarted { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
    public TaskCompletionSource LoginCancelled { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
    public LoginRequest? LoginRequest { get; private set; }
    public Func<CancellationToken, Task<DaemonEventSubscription>>? Subscription { get; set; }

    public Task NegotiateAsync(CancellationToken ct = default)
    {
        NegotiateCount++;
        return NegotiateError is { } error ? Task.FromException(error) : Task.CompletedTask;
    }
    public Task<Status> GetInfoAsync(CancellationToken ct = default) => Task.FromResult(new Status { Pid = 100, Socket = "fake-endpoint", ConfigHome = ConfigHome, IdleInMs = -1, IdlePaused = "subscribers", Subscribers = 1, Version = BuildVersion });
    public Task<VersionInfo> GetVersionAsync(CancellationToken ct = default) => Task.FromResult(new VersionInfo { Version = BuildVersion, ApiVersion = "1.1", MinApiVersion = "1.0" });
    public Task<IReadOnlyList<TunnelInfo>> GetTunnelsAsync(CancellationToken ct = default) { Count("tunnels"); return Task.FromResult<IReadOnlyList<TunnelInfo>>(Tunnels.ToArray()); }
    // --- Local configs (API 1.2 `dir` and `scope`): a fake of what the daemon resolves, keyed by root ---

    public Dictionary<string, FakeLocalConfig> LocalConfigs { get; } = new(StringComparer.OrdinalIgnoreCase);
    /// <summary>Every request with a directory: "&lt;operation&gt; &lt;dir&gt; &lt;scope&gt;".</summary>
    public List<string> DirRequests { get; } = [];
    public List<LocalConfigInitRequest> Inits { get; } = [];
    public FakeLocalConfig AddLocalConfig(string root)
    {
        var local = new FakeLocalConfig(root);
        LocalConfigs[root] = local;
        return local;
    }
    /// <summary>The nearest local config at or above <paramref name="dir"/> (CD-090).</summary>
    public FakeLocalConfig? FindLocal(string dir) => LocalConfigs.Values
        .Where(l => dir.Equals(l.Root, StringComparison.OrdinalIgnoreCase) || dir.StartsWith(l.Root.TrimEnd(Path.DirectorySeparatorChar) + Path.DirectorySeparatorChar, StringComparison.OrdinalIgnoreCase))
        .OrderByDescending(l => l.Root.Length).FirstOrDefault();
    private void Log(string operation, ConfigTarget? target) { if (target?.Dir is { } dir) DirRequests.Add($"{operation} {dir} {target.Scope ?? "merged"}"); }
    private static string Where(ConfigTarget? target) => target?.Dir is null ? "" : $" @{target.Scope ?? "merged"}";
    /// <summary>The local config a `scope=local` request writes, or null for the user config.</summary>
    private FakeLocalConfig? LocalOf(ConfigTarget? target) => target?.Scope == ConfigTarget.LocalScope
        ? FindLocal(target.Dir!) ?? throw Error(System.Net.HttpStatusCode.NotFound, "local_config_not_found", $"no local config above {target.Dir}")
        : null;
    public Task<LocalConfigInfo> FindLocalConfigAsync(string dir, CancellationToken ct = default)
    {
        DirRequests.Add($"find {dir}");
        return FindLocal(dir) is { } local
            ? Task.FromResult(new LocalConfigInfo { Root = local.Root, File = local.File })
            : Task.FromException<LocalConfigInfo>(Error(System.Net.HttpStatusCode.NotFound, "local_config_not_found", $"no .qalum/config above {dir}"));
    }
    public Task<LocalConfigInfo> InitLocalConfigAsync(LocalConfigInitRequest request, CancellationToken ct = default)
    {
        Inits.Add(request);
        if (LocalConfigs.ContainsKey(request.Dir)) return Task.FromException<LocalConfigInfo>(Conflict("local_config_exists", $"{request.Dir} already has a local config"));
        var local = AddLocalConfig(request.Dir);
        return Task.FromResult(new LocalConfigInfo { Root = local.Root, File = local.File });
    }

    public Task<IReadOnlyList<Connection>> GetConnectionsAsync(ConfigTarget? target = null, CancellationToken ct = default)
    {
        Count("connections"); Log("connections", target);
        if (target?.Dir is not { } dir) return Task.FromResult<IReadOnlyList<Connection>>(Connections.ToArray());
        var local = FindLocal(dir);
        var user = Connections.Select(c => c with { Source = "user" });
        if (target.Scope == ConfigTarget.GlobalScope) return Task.FromResult<IReadOnlyList<Connection>>(user.ToArray());
        var mine = local?.Connections.Select(c => c with { Source = local.File }).ToArray() ?? [];
        if (target.Scope == ConfigTarget.LocalScope) return Task.FromResult<IReadOnlyList<Connection>>(mine);
        return Task.FromResult<IReadOnlyList<Connection>>(mine.Concat(user.Where(u => mine.All(m => m.Name != u.Name))).OrderBy(c => c.Name, StringComparer.Ordinal).ToArray());
    }
    public Task<IReadOnlyList<ServerInfo>> GetServersAsync(ConfigTarget? target = null, CancellationToken ct = default)
    {
        Count("servers"); Log("servers", target);
        if (target?.Dir is not { } dir) return Task.FromResult<IReadOnlyList<ServerInfo>>(Servers.ToArray());
        var local = FindLocal(dir);
        var current = local?.CurrentServer ?? Servers.FirstOrDefault(s => s.Current == true)?.Name;
        var mine = local?.Servers.Select(s => s with { Source = local.File }).ToArray() ?? [];
        var merged = mine.Concat(Servers.Where(u => mine.All(m => m.Name != u.Name)).Select(s => s with { Source = "user" }));
        return Task.FromResult<IReadOnlyList<ServerInfo>>(merged.Select(s => s with { Current = s.Name == current }).OrderBy(s => s.Name, StringComparer.Ordinal).ToArray());
    }
    public Task<ServerInfo> GetServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        Task.FromResult((LocalOf(target)?.Servers ?? Servers).Single(s => s.Name == name));
    /// <summary>The single-connection read; the list may leave fields out, this one never does.</summary>
    public Dictionary<string, Connection> SavedConnections { get; } = [];
    public Task<Connection> GetConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default)
    {
        Count("connection:" + name); Log("connection:" + name, target);
        if (LocalOf(target) is { } local) return Task.FromResult(local.Connections.Single(c => c.Name == name));
        return Task.FromResult(SavedConnections.TryGetValue(name, out var full) ? full : Connections.Single(c => c.Name == name));
    }
    public Task<IReadOnlyList<DiagnosticResult>> GetDiagnosticsAsync(CancellationToken ct = default) { Count("diagnostics"); return Task.FromResult<IReadOnlyList<DiagnosticResult>>(Diagnostics.ToArray()); }
    public Task<RemoteStatus> SetRemoteManageConnectionsAsync(string server, bool enabled, bool manageConnections, CancellationToken ct = default)
    {
        if (RemoteError is { } error) return Task.FromException<RemoteStatus>(error);
        ManageSwitches.Add((server, enabled, manageConnections));
        var status = RemoteStatuses.Single(x => x.Server == server) with { Enabled = enabled, ManageConnections = manageConnections };
        RemoteStatuses.RemoveAll(x => x.Server == server); RemoteStatuses.Add(status);
        return Task.FromResult(status);
    }
    /// <summary>Every connect with a directory, and the PID it chose (API 1.2).</summary>
    public List<(string Name, string? Dir, int? Pid)> FolderConnects { get; } = [];
    /// <summary>When set, a connect may fail: return the daemon's refusal for (name, pid), or null to go ahead.</summary>
    public Func<string, int?, Exception?>? ConnectFailure { get; set; }
    public Task<TunnelInfo> ConnectAsync(string name, string? server = null, ConfigTarget? target = null, int? pid = null, CancellationToken ct = default)
    {
        if (target?.Dir is { } dir) FolderConnects.Add((name, dir, pid)); else Connects.Add((name, server));
        if (ConnectFailure?.Invoke(name, pid) is { } failure) return Task.FromException<TunnelInfo>(failure);
        var root = target?.Dir is { } d ? FindLocal(d)?.Root : null;
        var tunnel = new TunnelInfo { Name = name, Server = server ?? "work", State = "connected", Detached = true, Scope = root is null ? "global" : "local", Dir = root };
        Tunnels.RemoveAll(t => t.Name == name); Tunnels.Add(tunnel);
        return Task.FromResult(tunnel);
    }

    // --- Stacks (ST-): recorded and run by this fake as the daemon would ---

    public List<StackInfo> StackList { get; set; } = [];
    /// <summary>"add &lt;file&gt;", "up &lt;stack&gt; profiles=… pids=…", "down &lt;stack&gt;", "remove &lt;stack&gt;".</summary>
    public List<string> StackOps { get; } = [];
    public Exception? StackListError { get; set; }
    public Exception? AddStackError { get; set; }
    /// <summary>When set, an up may fail: return the daemon's refusal for the request, or null to go ahead.</summary>
    public Func<StackUpRequest, Exception?>? UpFailure { get; set; }
    public Task<IReadOnlyList<StackInfo>> GetStacksAsync(CancellationToken ct = default)
    {
        Count("stacks");
        return StackListError is { } error ? Task.FromException<IReadOnlyList<StackInfo>>(error) : Task.FromResult<IReadOnlyList<StackInfo>>(StackList.ToArray());
    }
    public Task<StackInfo> AddStackAsync(StackRequest request, CancellationToken ct = default)
    {
        StackOps.Add($"add {request.File}");
        if (AddStackError is { } error) return Task.FromException<StackInfo>(error);
        var dir = Path.GetDirectoryName(request.File!)!;
        var stack = new StackInfo { Name = Path.GetFileName(dir).ToLowerInvariant(), File = request.File!, Dir = dir, Connections = [new StackConnection { Name = "web", TunnelName = Path.GetFileName(dir).ToLowerInvariant() + "-web", State = "closed" }] };
        StackList.Add(stack);
        return Task.FromResult(stack);
    }
    public Task<StackInfo> UpStackAsync(string stack, StackUpRequest request, CancellationToken ct = default)
    {
        StackOps.Add($"up {stack} profiles={string.Join(',', request.Profiles ?? [])} pids={string.Join(',', (request.Pids ?? []).Select(p => $"{p.Key}:{p.Value}"))} detach={request.Detach}"
            + (request.Connections is { } named ? $" connections={string.Join(',', named)}" : ""));
        if (UpFailure?.Invoke(request) is { } failure) return Task.FromException<StackInfo>(failure);
        var info = StackList.Single(s => s.Name == stack);
        // ST-005: named connections open even with a profile, with what they depend on; otherwise those without a profile and the chosen profiles'.
        var opened = request.Connections is { } names
            ? names.Concat(info.Connections.Where(c => names.Contains(c.Name)).SelectMany(c => c.DependsOn ?? [])).ToHashSet()
            : info.Connections.Where(c => c.Profiles is not { Length: > 0 } || c.Profiles.Any(p => request.Profiles?.Contains(p) == true)).Select(c => c.Name).ToHashSet();
        var updated = info with
        {
            Connections = info.Connections.Select(c => opened.Contains(c.Name)
                ? c with { State = "connected", Tunnel = new TunnelInfo { Name = c.TunnelName, State = "connected", Public = $"https://{c.TunnelName}.example.com", Stack = stack, StackConnection = c.Name, Dir = info.Dir } }
                : c).ToArray()
        };
        StackList[StackList.IndexOf(info)] = updated;
        foreach (var c in updated.Connections.Where(c => c.Tunnel is not null)) { Tunnels.RemoveAll(t => t.Name == c.TunnelName); Tunnels.Add(c.Tunnel!); }
        return Task.FromResult(updated);
    }
    public Task<StackInfo> DownStackAsync(string stack, CancellationToken ct = default)
    {
        StackOps.Add($"down {stack}");
        var info = StackList.Single(s => s.Name == stack);
        var down = info with { Connections = info.Connections.Select(c => c with { State = "closed", Tunnel = null }).ToArray() };
        StackList[StackList.IndexOf(info)] = down;
        Tunnels.RemoveAll(t => t.Stack == stack);
        return Task.FromResult(down);
    }
    public Task<StackInfo> RemoveStackAsync(string stack, CancellationToken ct = default)
    {
        StackOps.Add($"remove {stack}");
        var info = StackList.Single(s => s.Name == stack);
        StackList.Remove(info);
        Tunnels.RemoveAll(t => t.Stack == stack);
        return Task.FromResult(info);
    }
    public Task<TunnelInfo> DisconnectAsync(string name, CancellationToken ct = default)
    {
        Disconnects.Add(name);
        var previous = Tunnels.First(t => t.Name == name);
        var stopped = previous with { State = "stopped" };
        Tunnels.Remove(previous); Tunnels.Add(stopped);
        return Task.FromResult(stopped);
    }
    public int DisconnectAllCount { get; private set; }
    public List<string> ConfigWrites { get; } = [];
    public Task<TunnelInfo[]> DisconnectAllAsync(CancellationToken ct = default)
    {
        DisconnectAllCount++;
        var stopped = Tunnels.Select(t => t with { State = "stopped" }).ToArray();
        Tunnels = stopped.ToList();
        return Task.FromResult(stopped);
    }
    public Task<ServerInfo> AddServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default)
    {
        var servers = LocalOf(target)?.Servers ?? Servers;
        if (servers.Any(s => s.Name == name)) throw Conflict("server_exists", $"a server named {name} already exists");
        ConfigWrites.Add($"add-server {name} {host}{Where(target)}");
        var server = new ServerInfo { Name = name, Host = host, DeviceKey = "none" };
        servers.Add(server);
        return Task.FromResult(server);
    }
    public Task<ServerInfo> UpdateServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default)
    {
        ConfigWrites.Add($"update-server {name} {host}{Where(target)}");
        var servers = LocalOf(target)?.Servers ?? Servers;
        var old = servers.Single(s => s.Name == name);
        var server = old with { Host = host };
        servers[servers.IndexOf(old)] = server;
        return Task.FromResult(server);
    }
    public Task RemoveServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default)
    {
        ConfigWrites.Add($"remove-server {name}{Where(target)}");
        (LocalOf(target)?.Servers ?? Servers).RemoveAll(s => s.Name == name);
        return Task.CompletedTask;
    }
    public Task<ServerInfo> UseServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default)
    {
        ConfigWrites.Add($"use-server {name}{Where(target)}");
        if (LocalOf(target) is { } local)
        {
            // CD-093: a server only in the user config is written into the local config by name and address.
            if (local.Servers.All(s => s.Name != name)) local.Servers.Add(Servers.Single(s => s.Name == name) with { Current = null });
            local.CurrentServer = name;
            return Task.FromResult(local.Servers.Single(s => s.Name == name) with { Current = true });
        }
        Servers = Servers.Select(s => s with { Current = s.Name == name }).ToList();
        return Task.FromResult(Servers.Single(s => s.Name == name));
    }
    public ConnectionRequest? LastConnectionRequest { get; private set; }
    public Task<Connection> AddConnectionAsync(ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default)
    {
        var connections = LocalOf(target)?.Connections ?? Connections;
        if (connections.Any(c => c.Name == request.Name)) throw Conflict("connection_exists", $"a connection named {request.Name} already exists");
        if (request.ServiceAuto == true && LocalOf(target) is null)
            throw Error(System.Net.HttpStatusCode.BadRequest, "bad_request", "an automatic port needs a local config");
        LastConnectionRequest = request;
        ConfigWrites.Add($"add-connection {request.Name}{Where(target)}");
        var connection = ToConnection(request.Name!, request);
        connections.Add(connection);
        return Task.FromResult(connection);
    }
    /// <summary>Thrown by UpdateConnectionAsync while set: a PUT the daemon refuses.</summary>
    public Exception? UpdateConnectionError { get; set; }
    public Task<Connection> UpdateConnectionAsync(string name, ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default)
    {
        if (UpdateConnectionError is { } error) return Task.FromException<Connection>(error);
        var connections = LocalOf(target)?.Connections ?? Connections;
        LastConnectionRequest = request;
        ConfigWrites.Add($"update-connection {name}{Where(target)}");
        var connection = ToConnection(name, request);
        connections[connections.FindIndex(c => c.Name == name)] = connection;
        return Task.FromResult(connection);
    }
    /// <summary>`POST /connections/{name}/rename`, with the daemon's refusals (V5).</summary>
    public Task<Connection> RenameConnectionAsync(string name, string newName, ConfigTarget? target = null, CancellationToken ct = default)
    {
        ConfigWrites.Add($"rename-connection {name} {newName}{Where(target)}");
        var connections = LocalOf(target)?.Connections ?? Connections;
        if (Tunnels.Any(t => t.Name == name && t.State is "connecting" or "connected" or "reconnecting"))
            return Task.FromException<Connection>(Conflict("tunnel_running", $"a tunnel is running under {name}; run qalum disconnect {name} first"));
        if (connections.Any(c => c.Name == newName))
            return Task.FromException<Connection>(Conflict("connection_exists", $"a connection named {newName} already exists"));
        var index = connections.FindIndex(c => c.Name == name);
        var renamed = connections[index] with { Name = newName };
        connections[index] = renamed;
        return Task.FromResult(renamed);
    }
    public Task RemoveConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default)
    {
        ConfigWrites.Add($"remove-connection {name}{Where(target)}");
        (LocalOf(target)?.Connections ?? Connections).RemoveAll(c => c.Name == name);
        return Task.CompletedTask;
    }
    private static Connection ToConnection(string name, ConnectionRequest r) => new()
    {
        Name = name, App = r.App, ServiceHost = r.ServiceHost, ServicePort = r.ServicePort, ServiceProtocol = r.ServiceProtocol,
        ServiceSni = r.ServiceSni, ServiceTlsVerify = r.ServiceTlsVerify, Detach = r.Detach, Inspect = r.Inspect,
        InspectMaxEntries = r.InspectMaxEntries, InspectMaxMb = r.InspectMaxMb, Restart = r.Restart,
        ServiceAuto = r.ServiceAuto, ServiceDir = r.ServiceDir, ServicePortRange = r.ServicePortRange
    };
    private static DaemonApiException Conflict(string code, string message) => Error(System.Net.HttpStatusCode.Conflict, code, message);
    public static DaemonApiException Error(System.Net.HttpStatusCode status, string code, string message, AutoCandidate[]? candidates = null, string? connection = null) =>
        new(status, new ApiError { Error = message, ErrorCode = code, ExitCode = 2, Candidates = candidates, Connection = connection });
    public Task<DaemonEventSubscription> SubscribeEventsAsync(CancellationToken ct = default) => Subscription?.Invoke(ct) ?? eventTransport.SubscribeEventsAsync(ct);
    public async IAsyncEnumerable<DaemonEvent> FollowEventsAsync([EnumeratorCancellation] CancellationToken ct = default)
    {
        await Task.Delay(Timeout.Infinite, ct);
        yield break;
    }
    public async IAsyncEnumerable<LogLine> FollowLogsAsync(string name, [EnumeratorCancellation] CancellationToken ct = default)
    {
        LogSubscriptions.Add(name);
        await Task.Delay(Timeout.Infinite, ct);
        yield break;
    }
    public async IAsyncEnumerable<LoginEvent> LoginAsync(LoginRequest request, [EnumeratorCancellation] CancellationToken ct = default)
    {
        LoginRequest = request;
        LoginStarted.TrySetResult();
        try { await foreach (var item in LoginMessages.Reader.ReadAllAsync(ct)) yield return item; }
        finally { if (ct.IsCancellationRequested) LoginCancelled.TrySetResult(); }
    }
    public Task AnswerLoginAsync(string id, string answer, CancellationToken ct = default) { Answers.Add((id, answer)); return Task.CompletedTask; }
    public Task CancelLoginAsync(string id, CancellationToken ct = default) { CancelledLogins.Add(id); return Task.CompletedTask; }
    /// <summary>The language of each inspector login Desktop asked for.</summary>
    public List<string> InspectorLanguages { get; } = [];
    public Task<WebInfo> CreateInspectorSessionAsync(string lang, CancellationToken ct = default)
    {
        InspectorLanguages.Add(lang);
        return Task.FromResult(new WebInfo { Url = "http://127.0.0.1:4653/", Login = "http://127.0.0.1:4653/login?c=test-once" });
    }
    public Task ShutdownAsync(CancellationToken ct = default) { ShutdownCount++; return Task.CompletedTask; }
    public Task<IReadOnlyList<RemoteStatus>> GetRemoteAsync(CancellationToken ct = default) { Count("remote"); return Task.FromResult<IReadOnlyList<RemoteStatus>>(RemoteStatuses.ToArray()); }
    public Task<RemoteStatus> SetRemoteAsync(string server, bool enabled, CancellationToken ct = default)
    {
        if (RemoteError is { } error) return Task.FromException<RemoteStatus>(error);
        RemoteSwitches.Add((server, enabled));
        var status = new RemoteStatus { Server = server, Enabled = enabled, Paired = true, State = enabled ? "connected" : "off" };
        RemoteStatuses.RemoveAll(x => x.Server == server); RemoteStatuses.Add(status);
        return Task.FromResult(status);
    }
    public async IAsyncEnumerable<RemotePairingEvent> PairRemoteAsync(string server, [EnumeratorCancellation] CancellationToken ct = default)
    {
        PairingStarted.TrySetResult();
        if (PairingMessages is null) { yield return new RemotePairingEvent { Type = "done", DeviceId = "rd_test" }; yield break; }
        try
        {
            await foreach (var message in PairingMessages.Reader.ReadAllAsync(ct))
            {
                if (message.Type == "done")
                {
                    RemoteStatuses.RemoveAll(x => x.Server == server);
                    RemoteStatuses.Add(new RemoteStatus { Server = server, Enabled = false, Paired = true, State = "off", DeviceId = message.DeviceId });
                }
                yield return message;
            }
        }
        finally { PairingWasCancelled = ct.IsCancellationRequested; }
    }
    public Task<IReadOnlyList<RemoteConnectionPermission>> GetRemoteConnectionsAsync(string server, CancellationToken ct = default) =>
        Task.FromResult<IReadOnlyList<RemoteConnectionPermission>>(RemotePermissions.TryGetValue(server, out var values) ? values.ToArray() : []);
    public Task<RemoteConnectionPermission> SetRemoteConnectionAsync(string server, string name, bool allowed, CancellationToken ct = default)
    {
        if (RemoteError is { } error) return Task.FromException<RemoteConnectionPermission>(error);
        PermissionChanges.Add((server, name, allowed));
        var values = RemotePermissions[server];
        var old = values.Single(x => x.Name == name);
        var updated = old with { Allowed = allowed };
        values.Remove(old); values.Add(updated);
        return Task.FromResult(updated);
    }
    public Task<IReadOnlyList<CredentialInfo>> GetCredentialsAsync(CancellationToken ct = default) { Count("credentials"); return Task.FromResult<IReadOnlyList<CredentialInfo>>(Credentials.ToArray()); }
    public Task<CredentialLogoutResult> LogoutAsync(string server, CancellationToken ct = default)
    {
        Logouts.Add(server);
        Credentials = Credentials.Select(x => x.Server == server ? x with { Stored = false, State = "none", KeyId = null, Kind = null, Fingerprint = null, Account = null } : x).ToList();
        return Task.FromResult(LogoutResult ?? new CredentialLogoutResult { Server = server, Removed = true, Revoked = true, ServerClear = true });
    }
    // The view model disposes its client after each connection; this fake serves every reconnect,
    // so its event transport lives as long as the test.
    public void Dispose() => Disposed = true;

    private sealed class EventHandler(ChannelReader<string> lines) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) =>
            Task.FromResult(new HttpResponseMessage(System.Net.HttpStatusCode.OK) { Content = new StreamContent(new EventStream(lines)) });
    }
    /// <summary>An /events body that stays open and yields whatever the test writes.</summary>
    private sealed class EventStream(ChannelReader<string> lines) : Stream
    {
        private byte[] pending = [];
        private int offset;
        public override bool CanRead => true;
        public override bool CanSeek => false;
        public override bool CanWrite => false;
        public override long Length => throw new NotSupportedException();
        public override long Position { get => throw new NotSupportedException(); set => throw new NotSupportedException(); }
        public override void Flush() { }
        public override int Read(byte[] buffer, int offset, int count) => throw new NotSupportedException();
        public override async ValueTask<int> ReadAsync(Memory<byte> buffer, CancellationToken ct = default)
        {
            if (offset == pending.Length)
            {
                if (!await lines.WaitToReadAsync(ct)) return 0;
                if (!lines.TryRead(out var line)) return 0;
                pending = System.Text.Encoding.UTF8.GetBytes(line); offset = 0;
            }
            var count = Math.Min(buffer.Length, pending.Length - offset);
            pending.AsMemory(offset, count).CopyTo(buffer);
            offset += count;
            return count;
        }
        public override long Seek(long offset, SeekOrigin origin) => throw new NotSupportedException();
        public override void SetLength(long value) => throw new NotSupportedException();
        public override void Write(byte[] buffer, int offset, int count) => throw new NotSupportedException();
    }
}
