using System.IO.Pipes;
using System.Net;
using System.Net.Http.Json;
using System.Net.Sockets;
using System.Runtime.CompilerServices;
using System.Text.Json;

namespace Qalum.Api;

/// <summary>REST over the daemon's owner-only local IPC endpoint. No TCP fallback.</summary>
public sealed class DaemonClient : IDaemonClient
{
    private readonly HttpClient http;
    private string apiVersion = "1.2";
    public string ApiVersion => apiVersion;

    public DaemonClient(string socket) : this(CreateHandler(socket)) { }

    // An explicit handler is useful to test the exact wire protocol without a
    // running daemon. It cannot change the host or introduce a TCP fallback.
    public DaemonClient(HttpMessageHandler handler)
    {
        http = new HttpClient(handler, disposeHandler: true)
        {
            BaseAddress = new Uri("http://qalum-daemon/"),
            Timeout = Timeout.InfiniteTimeSpan,
            DefaultRequestVersion = HttpVersion.Version11,
            DefaultVersionPolicy = HttpVersionPolicy.RequestVersionExact
        };
    }

    private const int PipeConnectTimeoutMs = 2000;

    private static SocketsHttpHandler CreateHandler(string endpoint)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(endpoint);
        return new SocketsHttpHandler
        {
            UseProxy = false,
            AllowAutoRedirect = false,
            ConnectTimeout = TimeSpan.FromSeconds(10),
            ConnectCallback = async (_, ct) =>
            {
                if (OperatingSystem.IsWindows())
                {
                    const string prefix = @"\\.\pipe\";
                    if (!endpoint.StartsWith(prefix, StringComparison.OrdinalIgnoreCase))
                        throw new ArgumentException("The daemon endpoint must be a local named pipe.", nameof(endpoint));
                    var pipe = new NamedPipeClientStream(".", endpoint[prefix.Length..], PipeDirection.InOut, PipeOptions.Asynchronous);
                    // A bounded wait: an absent pipe means "no daemon", not "wait for one".
                    try { await pipe.ConnectAsync(PipeConnectTimeoutMs, ct).ConfigureAwait(false); return pipe; }
                    catch { pipe.Dispose(); throw; }
                }
                var socket = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
                try
                {
                    await socket.ConnectAsync(new UnixDomainSocketEndPoint(endpoint), ct).ConfigureAwait(false);
                    return new NetworkStream(socket, ownsSocket: true);
                }
                catch { socket.Dispose(); throw; }
            }
        };
    }

    /// <summary>
    /// The daemon API version this desktop needs: 1.1's configuration, credential and diagnostics endpoints, and 1.2's
    /// directories (`dir`, `scope`, `/local-config`) and stacks.
    /// </summary>
    public static readonly Version RequiredApiVersion = new(1, 2);

    public async Task NegotiateAsync(CancellationToken ct = default)
    {
        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
        deadline.CancelAfter(TimeSpan.FromSeconds(10));
        using var response = await http.GetAsync("_ping", HttpCompletionOption.ResponseHeadersRead, deadline.Token).ConfigureAwait(false);
        await EnsureSuccessAsync(response, deadline.Token).ConfigureAwait(false);
        if (!TryHeaderVersion(response, "API-Version", out var highest) ||
            !TryHeaderVersion(response, "Min-API-Version", out var lowest) || lowest > highest)
            throw new DaemonVersionException(DaemonVersionProblem.Invalid,
                $"the daemon reported no valid API version range (this client needs API {RequiredApiVersion})", required: RequiredApiVersion);
        if (highest < RequiredApiVersion)
            throw new DaemonVersionException(DaemonVersionProblem.DaemonTooOld,
                $"the daemon is too old: it supports API {lowest}-{highest}, this client needs API {RequiredApiVersion}", lowest, highest, RequiredApiVersion);
        if (lowest > RequiredApiVersion)
            throw new DaemonVersionException(DaemonVersionProblem.DesktopTooOld,
                $"this client is too old: the daemon supports API {lowest}-{highest} only, this client uses API {RequiredApiVersion}", lowest, highest, RequiredApiVersion);
        apiVersion = RequiredApiVersion.ToString();
    }

    private static bool TryHeaderVersion(HttpResponseMessage response, string name, out Version value)
    {
        value = new Version(0, 0);
        if (!response.Headers.TryGetValues(name, out var values)) return false;
        var versions = values.ToArray();
        return versions.Length == 1 && Version.TryParse(versions[0], out value!);
    }

    private string PathFor(string path) => $"v{apiVersion}/{path}";
    private static string Segment(string value)
    {
        ArgumentException.ThrowIfNullOrWhiteSpace(value);
        return Uri.EscapeDataString(value);
    }

    public Task<Status> GetInfoAsync(CancellationToken ct = default) => GetAsync<Status>("info", ct);
    public Task<VersionInfo> GetVersionAsync(CancellationToken ct = default) => GetAsync<VersionInfo>("version", ct);
    public async Task<IReadOnlyList<TunnelInfo>> GetTunnelsAsync(CancellationToken ct = default) => await GetAsync<TunnelInfo[]>("tunnels", ct).ConfigureAwait(false);
    public async Task<IReadOnlyList<Connection>> GetConnectionsAsync(ConfigTarget? target = null, CancellationToken ct = default) =>
        await GetAsync<Connection[]>("connections" + Query(target), ct).ConfigureAwait(false);
    public async Task<IReadOnlyList<ServerInfo>> GetServersAsync(ConfigTarget? target = null, CancellationToken ct = default) =>
        await GetAsync<ServerInfo[]>("servers" + Query(target), ct).ConfigureAwait(false);
    public Task<TunnelInfo> GetTunnelAsync(string name, CancellationToken ct = default) => GetAsync<TunnelInfo>($"tunnels/{Segment(name)}", ct);
    public Task<TunnelInfo> ConnectAsync(string name, string? server = null, ConfigTarget? target = null, int? pid = null, CancellationToken ct = default) =>
        SendJsonAsync<TunnelInfo>(HttpMethod.Post, $"connections/{Segment(name)}/connect" + Query(target), new ConnectRequest { Detach = true, Server = server, Pid = pid }, ct);
    public Task<TunnelInfo> DisconnectAsync(string name, CancellationToken ct = default) => SendJsonAsync<TunnelInfo>(HttpMethod.Delete, $"tunnels/{Segment(name)}", null, ct);
    public Task<TunnelInfo[]> DisconnectAllAsync(CancellationToken ct = default) => SendJsonAsync<TunnelInfo[]>(HttpMethod.Delete, "tunnels", null, ct);
    public Task<ServerInfo> GetServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        GetAsync<ServerInfo>($"servers/{Segment(name)}" + Query(target), ct);
    public Task<ServerInfo> AddServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<ServerInfo>(HttpMethod.Post, "servers" + Query(target), new ServerRequest { Name = name, Host = host }, ct);
    public Task<ServerInfo> UpdateServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<ServerInfo>(HttpMethod.Patch, $"servers/{Segment(name)}" + Query(target), new ServerRequest { Host = host }, ct);
    public Task RemoveServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendEmptyAsync(HttpMethod.Delete, $"servers/{Segment(name)}" + Query(target), null, ct);
    public Task<ServerInfo> UseServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<ServerInfo>(HttpMethod.Put, "current-server" + Query(target), new CurrentServerRequest { Server = name }, ct);
    public Task<Connection> GetConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        GetAsync<Connection>($"connections/{Segment(name)}" + Query(target), ct);
    public Task<Connection> AddConnectionAsync(ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<Connection>(HttpMethod.Post, "connections" + Query(target), request, ct);
    // The body carries the same name as the path: PUT replaces a connection, it never renames one.
    public Task<Connection> UpdateConnectionAsync(string name, ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<Connection>(HttpMethod.Put, $"connections/{Segment(name)}" + Query(target), request with { Name = name }, ct);
    // `qalum config connection rename <name> <newName> [--global|--local]`: only the name changes; the daemon refuses
    // while a tunnel runs under the name (409 tunnel_running) or the new name is taken (409 connection_exists).
    public Task<Connection> RenameConnectionAsync(string name, string newName, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendJsonAsync<Connection>(HttpMethod.Post, $"connections/{Segment(name)}/rename" + Query(target), new ConnectionRenameRequest { Name = newName }, ct);
    public Task RemoveConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) =>
        SendEmptyAsync(HttpMethod.Delete, $"connections/{Segment(name)}" + Query(target), null, ct);
    public Task<LocalConfigInfo> FindLocalConfigAsync(string dir, CancellationToken ct = default) =>
        GetAsync<LocalConfigInfo>("local-config" + ConfigTarget.Merged(dir).Query(), ct);
    public Task<LocalConfigInfo> InitLocalConfigAsync(LocalConfigInitRequest request, CancellationToken ct = default) =>
        SendJsonAsync<LocalConfigInfo>(HttpMethod.Post, "local-config", request, ct);
    public async Task<IReadOnlyList<StackInfo>> GetStacksAsync(CancellationToken ct = default) => await GetAsync<StackInfo[]>("stacks", ct).ConfigureAwait(false);
    public Task<StackInfo> AddStackAsync(StackRequest request, CancellationToken ct = default) => SendJsonAsync<StackInfo>(HttpMethod.Post, "stacks", request, ct);
    // Detached: the daemon answers once every connection is connected, one after another (ST-022), so it may take a while.
    public Task<StackInfo> UpStackAsync(string stack, StackUpRequest request, CancellationToken ct = default) =>
        SendJsonAsync<StackInfo>(HttpMethod.Post, $"stacks/{Segment(stack)}/up", request with { Detach = true }, ct, TimeSpan.FromMinutes(5));
    public Task<StackInfo> DownStackAsync(string stack, CancellationToken ct = default) =>
        SendJsonAsync<StackInfo>(HttpMethod.Post, $"stacks/{Segment(stack)}/down", new StackDownRequest(), ct, TimeSpan.FromMinutes(2));
    public Task<StackInfo> RemoveStackAsync(string stack, CancellationToken ct = default) =>
        SendJsonAsync<StackInfo>(HttpMethod.Delete, $"stacks/{Segment(stack)}", null, ct, TimeSpan.FromMinutes(2));
    private static string Query(ConfigTarget? target) => target?.Query() ?? "";
    public async Task<IReadOnlyList<DiagnosticResult>> GetDiagnosticsAsync(CancellationToken ct = default) =>
        await GetAsync<DiagnosticResult[]>("diagnostics", ct).ConfigureAwait(false);
    public async Task<DaemonEventSubscription> SubscribeEventsAsync(CancellationToken ct = default)
    {
        using var request = Request(HttpMethod.Get, "events", null);
        var response = await http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, ct).ConfigureAwait(false);
        try
        {
            await EnsureSuccessAsync(response, ct).ConfigureAwait(false);
            var stream = await response.Content.ReadAsStreamAsync(ct).ConfigureAwait(false);
            return new DaemonEventSubscription(response, stream, ct);
        }
        catch { response.Dispose(); throw; }
    }

    public async IAsyncEnumerable<DaemonEvent> FollowEventsAsync([EnumeratorCancellation] CancellationToken ct = default)
    {
        await using var subscription = await SubscribeEventsAsync(ct).ConfigureAwait(false);
        await foreach (var item in subscription.Events.WithCancellation(ct).ConfigureAwait(false)) yield return item;
    }
    public IAsyncEnumerable<LogLine> FollowLogsAsync(string name, CancellationToken ct = default) => StreamAsync<LogLine>(HttpMethod.Get, $"tunnels/{Segment(name)}/logs?follow=true", null, ct);
    public IAsyncEnumerable<LoginEvent> LoginAsync(LoginRequest request, CancellationToken ct = default) => StreamAsync<LoginEvent>(HttpMethod.Post, "logins", request, ct);
    public Task AnswerLoginAsync(string id, string answer, CancellationToken ct = default) => SendEmptyAsync(HttpMethod.Post, $"logins/{Segment(id)}/answer", new LoginAnswer { Answer = answer }, ct);
    public Task CancelLoginAsync(string id, CancellationToken ct = default) => SendEmptyAsync(HttpMethod.Delete, $"logins/{Segment(id)}", null, ct);
    /// <summary>A one-time inspector login whose page speaks <paramref name="lang"/> (empty: the daemon's language).</summary>
    public Task<WebInfo> CreateInspectorSessionAsync(string lang, CancellationToken ct = default) => SendJsonAsync<WebInfo>(HttpMethod.Post, "inspector/sessions", new InspectorSessionRequest { Lang = lang }, ct);
    public Task<WebInfo> CreateInspectorSessionAsync(InspectorSessionRequest request, CancellationToken ct = default) => SendJsonAsync<WebInfo>(HttpMethod.Post, "inspector/sessions", request, ct);
    public Task ShutdownAsync(CancellationToken ct = default) => SendEmptyAsync(HttpMethod.Post, "shutdown", null, ct);
    public async Task<IReadOnlyList<RemoteStatus>> GetRemoteAsync(CancellationToken ct = default) =>
        await GetAsync<RemoteStatus[]>("remote", ct).ConfigureAwait(false);
    public Task<RemoteStatus> SetRemoteAsync(string server, bool enabled, CancellationToken ct = default) =>
        SendJsonAsync<RemoteStatus>(HttpMethod.Put, $"remote/{Segment(server)}", new RemoteRequest { Enabled = enabled }, ct);
    // `enabled` is always sent with its current value, so changing one switch never flips the other.
    public Task<RemoteStatus> SetRemoteManageConnectionsAsync(string server, bool enabled, bool manageConnections, CancellationToken ct = default) =>
        SendJsonAsync<RemoteStatus>(HttpMethod.Put, $"remote/{Segment(server)}", new RemoteRequest { Enabled = enabled, ManageConnections = manageConnections }, ct);
    public IAsyncEnumerable<RemotePairingEvent> PairRemoteAsync(string server, CancellationToken ct = default) =>
        StreamAsync<RemotePairingEvent>(HttpMethod.Post, $"remote/{Segment(server)}/pairings", new { }, ct);
    public async Task<IReadOnlyList<RemoteConnectionPermission>> GetRemoteConnectionsAsync(string server, CancellationToken ct = default) =>
        await GetAsync<RemoteConnectionPermission[]>($"remote/{Segment(server)}/connections", ct).ConfigureAwait(false);
    public Task<RemoteConnectionPermission> SetRemoteConnectionAsync(string server, string name, bool allowed, CancellationToken ct = default) =>
        SendJsonAsync<RemoteConnectionPermission>(HttpMethod.Put, $"remote/{Segment(server)}/connections/{Segment(name)}", new RemoteConnectionPermissionRequest { Allowed = allowed }, ct);
    public async Task<IReadOnlyList<CredentialInfo>> GetCredentialsAsync(CancellationToken ct = default) =>
        await GetAsync<CredentialInfo[]>("credentials", ct).ConfigureAwait(false);
    public Task<CredentialLogoutResult> LogoutAsync(string server, CancellationToken ct = default) =>
        SendJsonAsync<CredentialLogoutResult>(HttpMethod.Delete, $"credentials/{Segment(server)}", null, ct);

    private Task<T> GetAsync<T>(string path, CancellationToken ct) => SendJsonAsync<T>(HttpMethod.Get, path, null, ct);
    private HttpRequestMessage Request(HttpMethod method, string path, object? body)
    {
        var request = new HttpRequestMessage(method, PathFor(path));
        if (body is not null) request.Content = JsonContent.Create(body, body.GetType(), options: DaemonJson.Options);
        return request;
    }

    private async Task<T> SendJsonAsync<T>(HttpMethod method, string path, object? body, CancellationToken ct, TimeSpan? timeout = null)
    {
        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
        deadline.CancelAfter(timeout ?? TimeSpan.FromSeconds(60));
        using var request = Request(method, path, body);
        using var response = await http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, deadline.Token).ConfigureAwait(false);
        await EnsureSuccessAsync(response, deadline.Token).ConfigureAwait(false);
        return await response.Content.ReadFromJsonAsync<T>(DaemonJson.Options, deadline.Token).ConfigureAwait(false)
            ?? throw new JsonException("The daemon returned an empty JSON response.");
    }

    private async Task SendEmptyAsync(HttpMethod method, string path, object? body, CancellationToken ct)
    {
        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
        deadline.CancelAfter(TimeSpan.FromSeconds(30));
        using var request = Request(method, path, body);
        using var response = await http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, deadline.Token).ConfigureAwait(false);
        await EnsureSuccessAsync(response, deadline.Token).ConfigureAwait(false);
    }

    private async IAsyncEnumerable<T> StreamAsync<T>(HttpMethod method, string path, object? body, [EnumeratorCancellation] CancellationToken ct)
    {
        using var request = Request(method, path, body);
        using var response = await http.SendAsync(request, HttpCompletionOption.ResponseHeadersRead, ct).ConfigureAwait(false);
        await EnsureSuccessAsync(response, ct).ConfigureAwait(false);
        await using var stream = await response.Content.ReadAsStreamAsync(ct).ConfigureAwait(false);
        using var reader = new StreamReader(stream);
        while (await reader.ReadLineAsync(ct).ConfigureAwait(false) is { } line)
        {
            if (string.IsNullOrWhiteSpace(line)) continue;
            yield return JsonSerializer.Deserialize<T>(line, DaemonJson.Options)
                ?? throw new JsonException("The daemon returned a null stream item.");
        }
    }

    private static async Task EnsureSuccessAsync(HttpResponseMessage response, CancellationToken ct)
    {
        if (response.IsSuccessStatusCode) return;
        ApiError? error;
        try { error = await response.Content.ReadFromJsonAsync<ApiError>(DaemonJson.Options, ct).ConfigureAwait(false); }
        catch (JsonException) { error = null; }
        throw new DaemonApiException(response.StatusCode, error ?? new ApiError
        { Error = $"The daemon returned HTTP {(int)response.StatusCode} ({response.ReasonPhrase}).", ExitCode = 1 });
    }

    public void Dispose() => http.Dispose();
}
