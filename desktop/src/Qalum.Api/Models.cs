using System.Text.Json;
using System.Text.Json.Serialization;

namespace Qalum.Api;

/// <summary>Wire model for APIError in docs/api/qalum-daemon.yaml.</summary>
public sealed record ApiError
{
    [JsonPropertyName("error")] public string Error { get; init; } = "";
    [JsonPropertyName("error_code")] public string? ErrorCode { get; init; }
    [JsonPropertyName("exit_code")] public int ExitCode { get; init; }
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
    [JsonPropertyName("exchange")] public Exchange? Exchange { get; init; }
    [JsonPropertyName("web")] public WebInfo? Web { get; init; }
    /// <summary>With <c>auto_port_ambiguous</c>: the servers found (CD-095); ask again with the chosen one's PID.</summary>
    [JsonPropertyName("candidates")] public AutoCandidate[]? Candidates { get; init; }
    /// <summary>For a stack: the connection the error is about.</summary>
    [JsonPropertyName("connection")] public string? Connection { get; init; }
    /// <summary>With <c>not_logged_in</c> from a stack's up: the server without a device key, by the name and address to log in with.</summary>
    [JsonPropertyName("server")] public ServerRequest? Server { get; init; }
}

/// <summary>Wire model for VersionInfo in docs/api/qalum-daemon.yaml.</summary>
public sealed record VersionInfo
{
    [JsonPropertyName("api_version")] public string ApiVersion { get; init; } = "";
    [JsonPropertyName("min_api_version")] public string MinApiVersion { get; init; } = "";
    [JsonPropertyName("version")] public string Version { get; init; } = "";
    [JsonPropertyName("os")] public string Os { get; init; } = "";
    [JsonPropertyName("arch")] public string Arch { get; init; } = "";
}

/// <summary>Wire model for Status in docs/api/qalum-daemon.yaml.</summary>
public sealed record Status
{
    [JsonPropertyName("pid")] public int Pid { get; init; }
    [JsonPropertyName("socket")] public string Socket { get; init; } = "";
    [JsonPropertyName("config_home")] public string? ConfigHome { get; init; }
    [JsonPropertyName("tunnels")] public int Tunnels { get; init; }
    [JsonPropertyName("idle_in_ms")] public int IdleInMs { get; init; }
    [JsonPropertyName("idle_paused")] public string? IdlePaused { get; init; }
    [JsonPropertyName("subscribers")] public int Subscribers { get; init; }
    [JsonPropertyName("language")] public string? Language { get; init; }
    [JsonPropertyName("interactive")] public string? Interactive { get; init; }
    [JsonPropertyName("version")] public string Version { get; init; } = "";
    [JsonPropertyName("since")] public DateTimeOffset Since { get; init; }
}

/// <summary>Wire model for DaemonEvent in docs/api/qalum-daemon.yaml.</summary>
public sealed record DaemonEvent
{
    [JsonPropertyName("type")] public string Type { get; init; } = "";
    [JsonPropertyName("action")] public string Action { get; init; } = "";
    [JsonPropertyName("name")] public string? Name { get; init; }
    /// <summary>For <c>config</c> events: <c>servers</c>, <c>connections</c> or <c>stacks</c>.</summary>
    [JsonPropertyName("resource")] public string? Resource { get; init; }
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
    [JsonPropertyName("warning")] public string? Warning { get; init; }
    [JsonPropertyName("time")] public DateTimeOffset Time { get; init; }
}

/// <summary>Wire model for TunnelSpec in docs/api/qalum-daemon.yaml.</summary>
public sealed record TunnelSpec
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("server")] public string? Server { get; init; }
    [JsonPropertyName("credential")] public CredentialSpec? Credential { get; init; }
    [JsonPropertyName("app")] public string? App { get; init; }
    [JsonPropertyName("accept_random")] public bool? AcceptRandom { get; init; }
    [JsonPropertyName("service_host")] public string? ServiceHost { get; init; }
    [JsonPropertyName("service_port")] public int? ServicePort { get; init; }
    [JsonPropertyName("service_protocol")] public string? ServiceProtocol { get; init; }
    [JsonPropertyName("service_sni")] public string? ServiceSni { get; init; }
    [JsonPropertyName("service_tls_verify")] public bool? ServiceTlsVerify { get; init; }
    [JsonPropertyName("detach")] public bool? Detach { get; init; }
    [JsonPropertyName("auto")] public AutoSpec? Auto { get; init; }
    [JsonPropertyName("inspect")] public InspectSpec? Inspect { get; init; }
}

/// <summary>Wire model for CredentialSpec in docs/api/qalum-daemon.yaml.</summary>
public sealed record CredentialSpec
{
    [JsonPropertyName("kind")] public string Kind { get; init; } = "";
    [JsonPropertyName("token")] public string? Token { get; init; }
    [JsonPropertyName("server_host")] public string? ServerHost { get; init; }
}

/// <summary>Wire model for LoginRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record LoginRequest
{
    [JsonPropertyName("server")] public string Server { get; init; } = "";
    [JsonPropertyName("name")] public string? Name { get; init; }
    [JsonPropertyName("label")] public string? Label { get; init; }
    [JsonPropertyName("new_key")] public bool? NewKey { get; init; }
    [JsonPropertyName("timeout_seconds")] public int? TimeoutSeconds { get; init; }
    [JsonPropertyName("lang")] public string? Lang { get; init; }
}

/// <summary>Wire model for LoginEvent in docs/api/qalum-daemon.yaml.</summary>
public sealed record LoginEvent
{
    [JsonPropertyName("type")] public string Type { get; init; } = "";
    [JsonPropertyName("id")] public string? Id { get; init; }
    [JsonPropertyName("stream")] public string? Stream { get; init; }
    [JsonPropertyName("text")] public string? Text { get; init; }
    [JsonPropertyName("url")] public string? Url { get; init; }
    [JsonPropertyName("fingerprint")] public string? Fingerprint { get; init; }
    [JsonPropertyName("expires_in_seconds")] public int? ExpiresInSeconds { get; init; }
    [JsonPropertyName("question")] public string? Question { get; init; }
    [JsonPropertyName("default")] public string? Default { get; init; }
    [JsonPropertyName("server")] public string? Server { get; init; }
    [JsonPropertyName("key_id")] public string? KeyId { get; init; }
    [JsonPropertyName("account")] public Account? Account { get; init; }
    [JsonPropertyName("kept")] public bool? Kept { get; init; }
    [JsonPropertyName("error")] public string? Error { get; init; }
    [JsonPropertyName("error_code")] public string? ErrorCode { get; init; }
    [JsonPropertyName("exit_code")] public int? ExitCode { get; init; }
}

/// <summary>Wire model for LoginAnswer in docs/api/qalum-daemon.yaml.</summary>
public sealed record LoginAnswer
{
    [JsonPropertyName("answer")] public string Answer { get; init; } = "";
}

/// <summary>Wire model for Account in docs/api/qalum-daemon.yaml.</summary>
public sealed record Account
{
    [JsonPropertyName("id")] public string Id { get; init; } = "";
    [JsonPropertyName("name")] public string? Name { get; init; }
    [JsonPropertyName("display_name")] public string? DisplayName { get; init; }
}

/// <summary>Wire model for ServerInfo in docs/api/qalum-daemon.yaml.</summary>
public sealed record ServerInfo
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("host")] public string Host { get; init; } = "";
    /// <summary>With <c>dir</c>: <c>user</c>, or the local config file's absolute path (CD-091).</summary>
    [JsonPropertyName("source")] public string? Source { get; init; }
    [JsonPropertyName("current")] public bool? Current { get; init; }
    [JsonPropertyName("device_key")] public string DeviceKey { get; init; } = "";
}

/// <summary>Wire model for Connection in docs/api/qalum-daemon.yaml.</summary>
public sealed record Connection
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    /// <summary>With <c>dir</c>: <c>user</c>, or the local config file's absolute path (CD-091).</summary>
    [JsonPropertyName("source")] public string? Source { get; init; }
    [JsonPropertyName("app")] public string? App { get; init; }
    [JsonPropertyName("service_host")] public string? ServiceHost { get; init; }
    /// <summary>0 when <see cref="ServiceAuto"/>.</summary>
    [JsonPropertyName("service_port")] public int ServicePort { get; init; }
    /// <summary>An automatic port (CD-094); only in a local config.</summary>
    [JsonPropertyName("service_auto")] public bool? ServiceAuto { get; init; }
    [JsonPropertyName("service_dir")] public string? ServiceDir { get; init; }
    [JsonPropertyName("service_port_range")] public string? ServicePortRange { get; init; }
    [JsonPropertyName("service_protocol")] public string? ServiceProtocol { get; init; }
    [JsonPropertyName("service_sni")] public string? ServiceSni { get; init; }
    [JsonPropertyName("service_tls_verify")] public bool? ServiceTlsVerify { get; init; }
    [JsonPropertyName("accept_random")] public bool? AcceptRandom { get; init; }
    [JsonPropertyName("detach")] public bool? Detach { get; init; }
    [JsonPropertyName("inspect")] public bool? Inspect { get; init; }
    [JsonPropertyName("inspect_max_entries")] public int? InspectMaxEntries { get; init; }
    [JsonPropertyName("inspect_max_mb")] public int? InspectMaxMb { get; init; }
    [JsonPropertyName("restart")] public string? Restart { get; init; }
}

/// <summary>Wire model for ServerRequest in docs/api/qalum-daemon.yaml (`POST /servers`, `PATCH /servers/{name}`).</summary>
public sealed record ServerRequest
{
    [JsonPropertyName("name"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingNull)] public string? Name { get; init; }
    [JsonPropertyName("host")] public string Host { get; init; } = "";
}

/// <summary>Wire model for CurrentServerRequest in docs/api/qalum-daemon.yaml (`PUT /current-server`).</summary>
public sealed record CurrentServerRequest
{
    [JsonPropertyName("server")] public string Server { get; init; } = "";
}

/// <summary>Wire model for DiagnosticResult in docs/api/qalum-daemon.yaml (`GET /diagnostics`, the `doctor --json` shape).</summary>
public sealed record DiagnosticResult
{
    [JsonPropertyName("check")] public string Check { get; init; } = "";
    [JsonPropertyName("status")] public string Status { get; init; } = "";
    [JsonPropertyName("message")] public string? Message { get; init; }
}

/// <summary>
/// Wire model for ConnectionRequest in docs/api/qalum-daemon.yaml (`POST /connections`, `PUT /connections/{name}`,
/// the connection of `POST /local-config`). An absent field is the empty one (the daemon decodes both alike and gives it
/// the default the CLI flag has), so a field left unset (null, false, 0) is not sent.
/// </summary>
public sealed record ConnectionRequest
{
    [JsonPropertyName("name")] public string? Name { get; init; }
    [JsonPropertyName("app")] public string? App { get; init; }
    [JsonPropertyName("service_host")] public string? ServiceHost { get; init; }
    /// <summary>1-65535; 0 with <see cref="ServiceAuto"/>. Always sent, as the daemon's own type always has it.</summary>
    [JsonPropertyName("service_port")] public int ServicePort { get; init; }
    /// <summary>An automatic port (CD-094): only for a local config, the daemon refuses it elsewhere.</summary>
    [JsonPropertyName("service_auto")] public bool? ServiceAuto { get; init; }
    [JsonPropertyName("service_dir")] public string? ServiceDir { get; init; }
    [JsonPropertyName("service_port_range")] public string? ServicePortRange { get; init; }
    [JsonPropertyName("service_protocol")] public string? ServiceProtocol { get; init; }
    [JsonPropertyName("service_sni")] public string? ServiceSni { get; init; }
    [JsonPropertyName("service_tls_verify"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)] public bool ServiceTlsVerify { get; init; }
    [JsonPropertyName("detach"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)] public bool Detach { get; init; }
    [JsonPropertyName("inspect"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)] public bool Inspect { get; init; }
    [JsonPropertyName("inspect_max_entries"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)] public int InspectMaxEntries { get; init; }
    [JsonPropertyName("inspect_max_mb"), JsonIgnore(Condition = JsonIgnoreCondition.WhenWritingDefault)] public int InspectMaxMb { get; init; }
    [JsonPropertyName("restart")] public string? Restart { get; init; }
}

/// <summary>Wire model for ConnectionRenameRequest in docs/api/qalum-daemon.yaml (`POST /connections/{name}/rename`).</summary>
public sealed record ConnectionRenameRequest
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
}

/// <summary>Wire model for ConnectRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record ConnectRequest
{
    [JsonPropertyName("detach")] public bool? Detach { get; init; }
    [JsonPropertyName("server")] public string? Server { get; init; }
    /// <summary>The automatic-port candidate chosen after <c>409 auto_port_ambiguous</c> (CD-095).</summary>
    [JsonPropertyName("pid")] public int? Pid { get; init; }
    /// <summary>Open even while the fixed service port is closed, as <c>connect --no-check</c>.</summary>
    [JsonPropertyName("no_check")] public bool? NoCheck { get; init; }
    [JsonPropertyName("overrides")] public ConnectionOverrides? Overrides { get; init; }
}

/// <summary>Wire model for ConnectionOverrides in docs/api/qalum-daemon.yaml: this run only, the saved connection stays.</summary>
public sealed record ConnectionOverrides
{
    [JsonPropertyName("app")] public string? App { get; init; }
    [JsonPropertyName("service_host")] public string? ServiceHost { get; init; }
    [JsonPropertyName("service_port")] public int? ServicePort { get; init; }
    [JsonPropertyName("service_protocol")] public string? ServiceProtocol { get; init; }
    [JsonPropertyName("service_sni")] public string? ServiceSni { get; init; }
    [JsonPropertyName("service_tls_verify")] public bool? ServiceTlsVerify { get; init; }
    [JsonPropertyName("random_fallback")] public string? RandomFallback { get; init; }
    [JsonPropertyName("inspect")] public bool? Inspect { get; init; }
}

/// <summary>Wire model for AutoCandidate in docs/api/qalum-daemon.yaml: a server found listening under the root (CD-095).</summary>
public sealed record AutoCandidate
{
    [JsonPropertyName("port")] public int Port { get; init; }
    [JsonPropertyName("host")] public string? Host { get; init; }
    [JsonPropertyName("pid")] public int Pid { get; init; }
    [JsonPropertyName("process")] public string? Process { get; init; }
    [JsonPropertyName("cwd")] public string? Cwd { get; init; }
}

/// <summary>Wire model for LocalConfigInfo in docs/api/qalum-daemon.yaml (`GET|POST /local-config`).</summary>
public sealed record LocalConfigInfo
{
    /// <summary>The directory holding <c>.qalum</c>: the root.</summary>
    [JsonPropertyName("root")] public string Root { get; init; } = "";
    [JsonPropertyName("file")] public string File { get; init; } = "";
}

/// <summary>Wire model for LocalConfigInitRequest in docs/api/qalum-daemon.yaml (`POST /local-config`, `config init`).</summary>
public sealed record LocalConfigInitRequest
{
    /// <summary>The directory that becomes the root; absolute and existing.</summary>
    [JsonPropertyName("dir")] public string Dir { get; init; } = "";
    [JsonPropertyName("server")] public ServerRequest? Server { get; init; }
    [JsonPropertyName("connection")] public ConnectionRequest? Connection { get; init; }
}

/// <summary>Wire model for StackRequest in docs/api/qalum-daemon.yaml (`POST /stacks`): <c>file</c> or <c>dir</c>, not both.</summary>
public sealed record StackRequest
{
    [JsonPropertyName("file")] public string? File { get; init; }
    [JsonPropertyName("dir")] public string? Dir { get; init; }
}

/// <summary>Wire model for StackInfo in docs/api/qalum-daemon.yaml: a stack and the state of its connections (ST-010, ST-011).</summary>
public sealed record StackInfo
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    /// <summary>The stack file's absolute path.</summary>
    [JsonPropertyName("file")] public string File { get; init; } = "";
    [JsonPropertyName("dir")] public string Dir { get; init; } = "";
    [JsonPropertyName("current_server")] public string? CurrentServer { get; init; }
    /// <summary>Why the file cannot be used now (gone, unreadable, invalid); null when it can.</summary>
    [JsonPropertyName("error")] public string? Error { get; init; }
    /// <summary>In dependency order (ST-004).</summary>
    [JsonPropertyName("connections")] public StackConnection[] Connections { get; init; } = [];
    [JsonPropertyName("orphans")] public TunnelInfo[]? Orphans { get; init; }
}

/// <summary>Wire model for StackConnection in docs/api/qalum-daemon.yaml.</summary>
public sealed record StackConnection
{
    /// <summary>As the file names it.</summary>
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    /// <summary><c>&lt;stack&gt;-&lt;name&gt;</c>: the tunnel's name in the daemon (ST-030).</summary>
    [JsonPropertyName("tunnel_name")] public string TunnelName { get; init; } = "";
    [JsonPropertyName("app")] public string? App { get; init; }
    [JsonPropertyName("service_host")] public string? ServiceHost { get; init; }
    [JsonPropertyName("service_port")] public int? ServicePort { get; init; }
    [JsonPropertyName("service_auto")] public bool? ServiceAuto { get; init; }
    [JsonPropertyName("service_dir")] public string? ServiceDir { get; init; }
    [JsonPropertyName("service_port_range")] public string? ServicePortRange { get; init; }
    [JsonPropertyName("service_protocol")] public string? ServiceProtocol { get; init; }
    [JsonPropertyName("inspect")] public bool? Inspect { get; init; }
    [JsonPropertyName("depends_on")] public string[]? DependsOn { get; init; }
    [JsonPropertyName("profiles")] public string[]? Profiles { get; init; }
    /// <summary><c>closed</c> (no tunnel of this stack for it), or the tunnel's state.</summary>
    [JsonPropertyName("state")] public string State { get; init; } = "";
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
}

/// <summary>Wire model for StackUpRequest in docs/api/qalum-daemon.yaml (`POST /stacks/{stack}/up`).</summary>
public sealed record StackUpRequest
{
    [JsonPropertyName("connections")] public string[]? Connections { get; init; }
    [JsonPropertyName("profiles")] public string[]? Profiles { get; init; }
    [JsonPropertyName("server")] public string? Server { get; init; }
    [JsonPropertyName("detach")] public bool? Detach { get; init; }
    /// <summary>Connection name to the automatic-port candidate chosen after <c>auto_port_ambiguous</c>.</summary>
    [JsonPropertyName("pids")] public Dictionary<string, int>? Pids { get; init; }
}

/// <summary>Wire model for StackDownRequest in docs/api/qalum-daemon.yaml (`POST /stacks/{stack}/down`).</summary>
public sealed record StackDownRequest
{
    [JsonPropertyName("remove_orphans")] public bool? RemoveOrphans { get; init; }
}

/// <summary>Wire model for StackMessage in docs/api/qalum-daemon.yaml: one line of an attached up (Desktop always detaches).</summary>
public sealed record StackMessage
{
    [JsonPropertyName("connection")] public string? Connection { get; init; }
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
    [JsonPropertyName("log")] public LogLine? Log { get; init; }
    [JsonPropertyName("end")] public StackEnd? End { get; init; }
}

/// <summary>Wire model for StackEnd in docs/api/qalum-daemon.yaml.</summary>
public sealed record StackEnd
{
    [JsonPropertyName("shutdown")] public bool? Shutdown { get; init; }
    [JsonPropertyName("connection")] public string? Connection { get; init; }
    [JsonPropertyName("error")] public string? Error { get; init; }
    [JsonPropertyName("exit_code")] public int? ExitCode { get; init; }
}

/// <summary>Wire model for AutoSpec in docs/api/qalum-daemon.yaml.</summary>
public sealed record AutoSpec
{
    [JsonPropertyName("dir")] public string Dir { get; init; } = "";
    [JsonPropertyName("port_min")] public int? PortMin { get; init; }
    [JsonPropertyName("port_max")] public int? PortMax { get; init; }
    [JsonPropertyName("pid")] public int Pid { get; init; }
    [JsonPropertyName("process")] public string? Process { get; init; }
    [JsonPropertyName("cwd")] public string? Cwd { get; init; }
}

/// <summary>Wire model for InspectSpec in docs/api/qalum-daemon.yaml.</summary>
public sealed record InspectSpec
{
    [JsonPropertyName("enabled")] public bool Enabled { get; init; }
    [JsonPropertyName("max_entries")] public int? MaxEntries { get; init; }
    [JsonPropertyName("max_bytes")] public long? MaxBytes { get; init; }
}

/// <summary>Wire model for TunnelInfo in docs/api/qalum-daemon.yaml.</summary>
public sealed record TunnelInfo
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("server")] public string Server { get; init; } = "";
    [JsonPropertyName("requested")] public string Requested { get; init; } = "";
    [JsonPropertyName("allocated")] public string? Allocated { get; init; }
    [JsonPropertyName("public")] public string? Public { get; init; }
    [JsonPropertyName("local_host")] public string? LocalHost { get; init; }
    [JsonPropertyName("local")] public int Local { get; init; }
    [JsonPropertyName("local_auto")] public bool? LocalAuto { get; init; }
    [JsonPropertyName("waiting")] public bool? Waiting { get; init; }
    [JsonPropertyName("service_dir")] public string? ServiceDir { get; init; }
    [JsonPropertyName("service_pid")] public int? ServicePid { get; init; }
    [JsonPropertyName("state")] public string State { get; init; } = "";
    [JsonPropertyName("attempt")] public int? Attempt { get; init; }
    [JsonPropertyName("next_in_ms")] public int? NextInMs { get; init; }
    [JsonPropertyName("reason")] public string? Reason { get; init; }
    [JsonPropertyName("reason_code")] public string? ReasonCode { get; init; }
    [JsonPropertyName("credential")] public string? Credential { get; init; }
    [JsonPropertyName("accept_random")] public bool? AcceptRandom { get; init; }
    [JsonPropertyName("no_substitute")] public bool? NoSubstitute { get; init; }
    [JsonPropertyName("retryable")] public bool Retryable { get; init; }
    [JsonPropertyName("requests")] public long Requests { get; init; }
    [JsonPropertyName("detached")] public bool Detached { get; init; }
    [JsonPropertyName("since")] public DateTimeOffset? Since { get; init; }
    [JsonPropertyName("exit_code")] public int? ExitCode { get; init; }
    [JsonPropertyName("inspect")] public bool Inspect { get; init; }
    [JsonPropertyName("origin")] public string? Origin { get; init; }
    [JsonPropertyName("instance_id")] public string? InstanceId { get; init; }
    /// <summary>For a tunnel of a saved connection: <c>global</c> or <c>local</c>, the config it came from.</summary>
    [JsonPropertyName("scope")] public string? Scope { get; init; }
    /// <summary>With scope <c>local</c>: the root's absolute path. With <see cref="Stack"/>: the stack file's directory.</summary>
    [JsonPropertyName("dir")] public string? Dir { get; init; }
    /// <summary>The stack the tunnel belongs to (ST-030). Ownership is this field, never the name.</summary>
    [JsonPropertyName("stack")] public string? Stack { get; init; }
    /// <summary>The connection's name in the stack file.</summary>
    [JsonPropertyName("stack_connection")] public string? StackConnection { get; init; }
}

/// <summary>Wire model for LogLine in docs/api/qalum-daemon.yaml.</summary>
public sealed record LogLine
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("ts")] public DateTimeOffset Ts { get; init; }
    [JsonPropertyName("text")] public string Text { get; init; } = "";
}

/// <summary>Wire model for ConnectMessage in docs/api/qalum-daemon.yaml.</summary>
public sealed record ConnectMessage
{
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
    [JsonPropertyName("log")] public LogLine? Log { get; init; }
    [JsonPropertyName("end")] public ConnectEnd? End { get; init; }
}

/// <summary>Wire model for ConnectEnd in docs/api/qalum-daemon.yaml.</summary>
public sealed record ConnectEnd
{
    [JsonPropertyName("shutdown")] public bool? Shutdown { get; init; }
    [JsonPropertyName("restarting")] public bool? Restarting { get; init; }
    [JsonPropertyName("tunnel")] public TunnelInfo? Tunnel { get; init; }
    [JsonPropertyName("error")] public string? Error { get; init; }
    [JsonPropertyName("exit_code")] public int? ExitCode { get; init; }
}

/// <summary>Wire model for ShutdownRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record ShutdownRequest
{
    [JsonPropertyName("restart")] public bool? Restart { get; init; }
}

/// <summary>Wire model for ShutdownResult in docs/api/qalum-daemon.yaml.</summary>
public sealed record ShutdownResult
{
    [JsonPropertyName("restored")] public string[] Restored { get; init; } = [];
    [JsonPropertyName("reattach")] public string[] Reattach { get; init; } = [];
    [JsonPropertyName("not_restored")] public ShutdownNotRestored[] NotRestored { get; init; } = [];
}

/// <summary>Wire model for ShutdownNotRestored in docs/api/qalum-daemon.yaml.</summary>
public sealed record ShutdownNotRestored
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("reason_code")] public string ReasonCode { get; init; } = "";
}

/// <summary>Wire model for ExchangeList in docs/api/qalum-daemon.yaml.</summary>
public sealed record ExchangeList
{
    [JsonPropertyName("summaries")] public Summary[]? Summaries { get; init; }
    [JsonPropertyName("exchanges")] public Exchange[]? Exchanges { get; init; }
    [JsonPropertyName("stats")] public Stats Stats { get; init; } = new();
}

/// <summary>Wire model for ExchangeMessage in docs/api/qalum-daemon.yaml.</summary>
public sealed record ExchangeMessage
{
    [JsonPropertyName("summary")] public Summary? Summary { get; init; }
    [JsonPropertyName("stats")] public Stats? Stats { get; init; }
    [JsonPropertyName("event")] public ExchangeEvent? Event { get; init; }
}

/// <summary>Wire model for ExchangeDetail in docs/api/qalum-daemon.yaml.</summary>
public sealed record ExchangeDetail
{
    [JsonPropertyName("exchange")] public Exchange Exchange { get; init; } = new();
    [JsonPropertyName("stats")] public Stats Stats { get; init; } = new();
}

/// <summary>Wire model for Summary in docs/api/qalum-daemon.yaml.</summary>
public sealed record Summary
{
    [JsonPropertyName("id")] public long Id { get; init; }
    [JsonPropertyName("replay_of")] public long? ReplayOf { get; init; }
    [JsonPropertyName("start")] public DateTimeOffset Start { get; init; }
    [JsonPropertyName("duration_ms")] public long DurationMs { get; init; }
    [JsonPropertyName("outcome")] public string Outcome { get; init; } = "";
    [JsonPropertyName("method")] public string Method { get; init; } = "";
    [JsonPropertyName("path")] public string Path { get; init; } = "";
    [JsonPropertyName("query")] public string? Query { get; init; }
    [JsonPropertyName("status")] public int? Status { get; init; }
    [JsonPropertyName("size")] public long Size { get; init; }
    [JsonPropertyName("messages")] public int? Messages { get; init; }
}

/// <summary>Wire model for Exchange in docs/api/qalum-daemon.yaml.</summary>
public sealed record Exchange
{
    [JsonPropertyName("id")] public long Id { get; init; }
    [JsonPropertyName("replay_of")] public long? ReplayOf { get; init; }
    [JsonPropertyName("start")] public DateTimeOffset Start { get; init; }
    [JsonPropertyName("duration_ms")] public long DurationMs { get; init; }
    [JsonPropertyName("outcome")] public string Outcome { get; init; } = "";
    [JsonPropertyName("error")] public string? Error { get; init; }
    [JsonPropertyName("method")] public string Method { get; init; } = "";
    [JsonPropertyName("path")] public string Path { get; init; } = "";
    [JsonPropertyName("query")] public string? Query { get; init; }
    [JsonPropertyName("remote")] public string? Remote { get; init; }
    [JsonPropertyName("target")] public string? Target { get; init; }
    [JsonPropertyName("request_header")] public Dictionary<string, string[]> RequestHeader { get; init; } = [];
    [JsonPropertyName("request_body")] public CapturedBody RequestBody { get; init; } = new();
    [JsonPropertyName("status")] public int? Status { get; init; }
    [JsonPropertyName("response_header")] public Dictionary<string, string[]>? ResponseHeader { get; init; }
    [JsonPropertyName("sent_header")] public Dictionary<string, string[]>? SentHeader { get; init; }
    [JsonPropertyName("response_body")] public CapturedBody ResponseBody { get; init; } = new();
    [JsonPropertyName("websocket")] public WebSocketInfo? Websocket { get; init; }
}

/// <summary>Wire model for Body in docs/api/qalum-daemon.yaml.</summary>
public sealed record CapturedBody
{
    [JsonPropertyName("size")] public long Size { get; init; }
    [JsonPropertyName("truncated")] public bool? Truncated { get; init; }
    [JsonPropertyName("encoding")] public string? Encoding { get; init; }
    [JsonPropertyName("data")] public string? Data { get; init; }
}

/// <summary>Wire model for WebSocket in docs/api/qalum-daemon.yaml.</summary>
public sealed record WebSocketInfo
{
    [JsonPropertyName("protocol")] public string Protocol { get; init; } = "";
    [JsonPropertyName("bytes_in")] public long BytesIn { get; init; }
    [JsonPropertyName("bytes_out")] public long BytesOut { get; init; }
    [JsonPropertyName("messages")] public WebSocketMessage[]? Messages { get; init; }
    [JsonPropertyName("total")] public int Total { get; init; }
    [JsonPropertyName("dropped")] public int? Dropped { get; init; }
    [JsonPropertyName("close_code")] public int? CloseCode { get; init; }
    [JsonPropertyName("close_reason")] public string? CloseReason { get; init; }
    [JsonPropertyName("parse_error")] public string? ParseError { get; init; }
}

/// <summary>Wire model for Event in docs/api/qalum-daemon.yaml.</summary>
public sealed record ExchangeEvent
{
    [JsonPropertyName("kind")] public string Kind { get; init; } = "";
    [JsonPropertyName("summary")] public Summary? Summary { get; init; }
}

/// <summary>Wire model for Stats in docs/api/qalum-daemon.yaml.</summary>
public sealed record Stats
{
    [JsonPropertyName("enabled")] public bool Enabled { get; init; }
    [JsonPropertyName("entries")] public int Entries { get; init; }
    [JsonPropertyName("bytes")] public long Bytes { get; init; }
    [JsonPropertyName("limits")] public InspectLimits Limits { get; init; } = new();
}

/// <summary>Wire model for RecordingRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record RecordingRequest
{
    [JsonPropertyName("enabled")] public bool Enabled { get; init; }
}

/// <summary>Wire model for ReplaySpec in docs/api/qalum-daemon.yaml.</summary>
public sealed record ReplaySpec
{
    [JsonPropertyName("method")] public string? Method { get; init; }
    [JsonPropertyName("path")] public string? Path { get; init; }
    [JsonPropertyName("header")] public Dictionary<string, string[]>? Header { get; init; }
    [JsonPropertyName("remove_header")] public string[]? RemoveHeader { get; init; }
    [JsonPropertyName("body")] public string? Body { get; init; }
    [JsonPropertyName("body_set")] public bool? BodySet { get; init; }
}

/// <summary>Wire model for InspectorSessionRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record InspectorSessionRequest
{
    [JsonPropertyName("port")] public int? Port { get; init; }
    [JsonPropertyName("lang")] public string? Lang { get; init; }
}

/// <summary>Wire model for WebInfo in docs/api/qalum-daemon.yaml.</summary>
public sealed record WebInfo
{
    [JsonPropertyName("port")] public int Port { get; init; }
    [JsonPropertyName("url")] public string Url { get; init; } = "";
    [JsonPropertyName("login")] public string? Login { get; init; }
    [JsonPropertyName("login_ttl_seconds")] public int? LoginTtlSeconds { get; init; }
    [JsonPropertyName("started")] public bool? Started { get; init; }
    [JsonPropertyName("revoked")] public int? Revoked { get; init; }
    [JsonPropertyName("free_port")] public int? FreePort { get; init; }
}

/// <summary>Wire model for RemoteStatus in docs/api/qalum-daemon.yaml.</summary>
public sealed record RemoteStatus
{
    [JsonPropertyName("server")] public string Server { get; init; } = "";
    [JsonPropertyName("enabled")] public bool Enabled { get; init; }
    [JsonPropertyName("paired")] public bool Paired { get; init; }
    [JsonPropertyName("device_id")] public string? DeviceId { get; init; }
    [JsonPropertyName("state")] public string State { get; init; } = "";
    [JsonPropertyName("since")] public DateTimeOffset? Since { get; init; }
    [JsonPropertyName("last_error")] public string? LastError { get; init; }
    /// <summary>Whether this server may create, change and delete user connections here (A3); absent from daemons without it.</summary>
    [JsonPropertyName("manage_connections")] public bool? ManageConnections { get; init; }
}

/// <summary>Wire model for RemoteRequest in docs/api/qalum-daemon.yaml.</summary>
public sealed record RemoteRequest
{
    [JsonPropertyName("enabled")] public bool Enabled { get; init; }
    [JsonPropertyName("manage_connections")] public bool? ManageConnections { get; init; }
}

public sealed record InspectLimits
{
    public int MaxEntries { get; init; }
    public long MaxBytes { get; init; }
    public long BodyLimit { get; init; }
}

public sealed record WebSocketMessage
{
    [JsonPropertyName("at")] public DateTimeOffset At { get; init; }
    [JsonPropertyName("from_client")] public bool FromClient { get; init; }
    [JsonPropertyName("type")] public string Type { get; init; } = "";
    [JsonPropertyName("data")] public CapturedBody Data { get; init; } = new();
    [JsonPropertyName("compressed")] public bool? Compressed { get; init; }
    [JsonPropertyName("still_compressed")] public bool? StillCompressed { get; init; }
}

/// <summary>One line of a daemon-owned Remote pairing. Pairing does not enable Remote.</summary>
public sealed record RemotePairingEvent
{
    [JsonPropertyName("type")] public string Type { get; init; } = "";
    [JsonPropertyName("url")] public string? Url { get; init; }
    [JsonPropertyName("code")] public string? Code { get; init; }
    [JsonPropertyName("device_id")] public string? DeviceId { get; init; }
    [JsonPropertyName("expires_at")] public DateTimeOffset? ExpiresAt { get; init; }
    [JsonPropertyName("error")] public string? Error { get; init; }
    [JsonPropertyName("error_code")] public string? ErrorCode { get; init; }
}

/// <summary>A user-global saved connection and its server-specific Remote permission.</summary>
public sealed record RemoteConnectionPermission
{
    [JsonPropertyName("name")] public string Name { get; init; } = "";
    [JsonPropertyName("service_host")] public string ServiceHost { get; init; } = "";
    [JsonPropertyName("service_port")] public int ServicePort { get; init; }
    [JsonPropertyName("service_protocol")] public string ServiceProtocol { get; init; } = "";
    [JsonPropertyName("allowed")] public bool Allowed { get; init; }
    [JsonPropertyName("available")] public bool Available { get; init; }
    [JsonPropertyName("reason")] public string? Reason { get; init; }
}

public sealed record RemoteConnectionPermissionRequest
{
    [JsonPropertyName("allowed")] public bool Allowed { get; init; }
}

/// <summary>Public credential metadata for a saved user-global server; never key material.</summary>
public sealed record CredentialInfo
{
    [JsonPropertyName("server")] public string Server { get; init; } = "";
    [JsonPropertyName("host")] public string Host { get; init; } = "";
    [JsonPropertyName("stored")] public bool Stored { get; init; }
    [JsonPropertyName("state")] public string State { get; init; } = "none";
    [JsonPropertyName("kind")] public string? Kind { get; init; }
    [JsonPropertyName("key_id")] public string? KeyId { get; init; }
    [JsonPropertyName("fingerprint")] public string? Fingerprint { get; init; }
    [JsonPropertyName("account")] public Account? Account { get; init; }
    [JsonPropertyName("problem")] public string? Problem { get; init; }
}

public sealed record CredentialLogoutResult
{
    [JsonPropertyName("server")] public string Server { get; init; } = "";
    [JsonPropertyName("removed")] public bool Removed { get; init; }
    [JsonPropertyName("revoked")] public bool Revoked { get; init; }
    [JsonPropertyName("server_clear")] public bool ServerClear { get; init; }
    [JsonPropertyName("warning")] public string? Warning { get; init; }
}
