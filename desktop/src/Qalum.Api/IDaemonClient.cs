namespace Qalum.Api;

public interface IDaemonClient : IDisposable
{
    Task NegotiateAsync(CancellationToken ct = default);
    Task<Status> GetInfoAsync(CancellationToken ct = default);
    Task<VersionInfo> GetVersionAsync(CancellationToken ct = default);
    Task<IReadOnlyList<TunnelInfo>> GetTunnelsAsync(CancellationToken ct = default);
    // A null target is the user config only (API 1.1's behaviour); see ConfigTarget.
    Task<IReadOnlyList<Connection>> GetConnectionsAsync(ConfigTarget? target = null, CancellationToken ct = default);
    Task<IReadOnlyList<ServerInfo>> GetServersAsync(ConfigTarget? target = null, CancellationToken ct = default);
    /// <summary>`POST /connections/{name}/connect`, detached. With a directory, as `connect` run there; <paramref name="pid"/> answers `auto_port_ambiguous`.</summary>
    Task<TunnelInfo> ConnectAsync(string name, string? server = null, ConfigTarget? target = null, int? pid = null, CancellationToken ct = default);
    Task<TunnelInfo> DisconnectAsync(string name, CancellationToken ct = default);
    Task<TunnelInfo[]> DisconnectAllAsync(CancellationToken ct = default);
    Task<ServerInfo> GetServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default);
    Task<ServerInfo> AddServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default);
    Task<ServerInfo> UpdateServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default);
    Task RemoveServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default);
    Task<ServerInfo> UseServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default);
    Task<Connection> GetConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default);
    Task<Connection> AddConnectionAsync(ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default);
    Task<Connection> UpdateConnectionAsync(string name, ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default);
    Task<Connection> RenameConnectionAsync(string name, string newName, ConfigTarget? target = null, CancellationToken ct = default);
    Task RemoveConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default);
    /// <summary>`GET /local-config?dir=`: the local config <paramref name="dir"/> falls under (404 `local_config_not_found` when none).</summary>
    Task<LocalConfigInfo> FindLocalConfigAsync(string dir, CancellationToken ct = default);
    /// <summary>`POST /local-config`: `config init` in <see cref="LocalConfigInitRequest.Dir"/>.</summary>
    Task<LocalConfigInfo> InitLocalConfigAsync(LocalConfigInitRequest request, CancellationToken ct = default);
    Task<IReadOnlyList<StackInfo>> GetStacksAsync(CancellationToken ct = default);
    Task<StackInfo> AddStackAsync(StackRequest request, CancellationToken ct = default);
    /// <summary>`POST /stacks/{stack}/up`, always detached (the answer comes once every connection is connected).</summary>
    Task<StackInfo> UpStackAsync(string stack, StackUpRequest request, CancellationToken ct = default);
    Task<StackInfo> DownStackAsync(string stack, CancellationToken ct = default);
    /// <summary>`DELETE /stacks/{stack}`: down, then forget it; the file stays.</summary>
    Task<StackInfo> RemoveStackAsync(string stack, CancellationToken ct = default);
    Task<IReadOnlyList<DiagnosticResult>> GetDiagnosticsAsync(CancellationToken ct = default);
    Task<DaemonEventSubscription> SubscribeEventsAsync(CancellationToken ct = default);
    IAsyncEnumerable<DaemonEvent> FollowEventsAsync(CancellationToken ct = default);
    IAsyncEnumerable<LogLine> FollowLogsAsync(string name, CancellationToken ct = default);
    IAsyncEnumerable<LoginEvent> LoginAsync(LoginRequest request, CancellationToken ct = default);
    Task AnswerLoginAsync(string id, string answer, CancellationToken ct = default);
    Task CancelLoginAsync(string id, CancellationToken ct = default);
    Task<WebInfo> CreateInspectorSessionAsync(string lang, CancellationToken ct = default);
    Task ShutdownAsync(CancellationToken ct = default);
    Task<IReadOnlyList<RemoteStatus>> GetRemoteAsync(CancellationToken ct = default);
    Task<RemoteStatus> SetRemoteAsync(string server, bool enabled, CancellationToken ct = default);
    Task<RemoteStatus> SetRemoteManageConnectionsAsync(string server, bool enabled, bool manageConnections, CancellationToken ct = default);
    IAsyncEnumerable<RemotePairingEvent> PairRemoteAsync(string server, CancellationToken ct = default);
    Task<IReadOnlyList<RemoteConnectionPermission>> GetRemoteConnectionsAsync(string server, CancellationToken ct = default);
    Task<RemoteConnectionPermission> SetRemoteConnectionAsync(string server, string name, bool allowed, CancellationToken ct = default);
    Task<IReadOnlyList<CredentialInfo>> GetCredentialsAsync(CancellationToken ct = default);
    Task<CredentialLogoutResult> LogoutAsync(string server, CancellationToken ct = default);
}
