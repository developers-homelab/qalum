using System.Net;
using System.Text;
using System.Text.Json;
using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

public sealed class ClientTests
{
    [Theory]
    [InlineData("1.2", "1.0")]
    [InlineData("1.2", "1.2")]
    [InlineData("1.4", "1.0")]
    [InlineData("2.0", "0.9")]
    public async Task NegotiatesTheApiThisDesktopNeeds(string highest, string minimum)
    {
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            Assert.Equal("http://qalum-daemon/_ping", request.RequestUri!.AbsoluteUri);
            Assert.False(request.Headers.Contains("Origin"));
            var response = Json("{}");
            response.Headers.Add("API-Version", highest);
            response.Headers.Add("Min-API-Version", minimum);
            return Task.FromResult(response);
        }));
        await client.NegotiateAsync();
        Assert.Equal("1.2", client.ApiVersion);
    }

    [Theory]
    [InlineData("1.1", "1.0", DaemonVersionProblem.DaemonTooOld, "the daemon is too old")]
    [InlineData("1.0", "1.0", DaemonVersionProblem.DaemonTooOld, "the daemon is too old")]
    [InlineData("0.9", "0.8", DaemonVersionProblem.DaemonTooOld, "the daemon is too old")]
    [InlineData("2.0", "2.0", DaemonVersionProblem.DesktopTooOld, "this client is too old")]
    [InlineData("invalid", "1.0", DaemonVersionProblem.Invalid, "no valid API version range")]
    [InlineData("1.0", "2.0", DaemonVersionProblem.Invalid, "no valid API version range")]
    public async Task IncompatibleApiSaysWhichSideToUpdate(string highest, string minimum, DaemonVersionProblem problem, string text)
    {
        // The client library speaks English; Desktop words the problem from Problem and the versions in its own language.
        using var client = new DaemonClient(new Handler((_, _) =>
        {
            var response = Json("{}");
            response.Headers.Add("API-Version", highest);
            response.Headers.Add("Min-API-Version", minimum);
            return Task.FromResult(response);
        }));
        var error = await Assert.ThrowsAsync<DaemonVersionException>(() => client.NegotiateAsync());
        Assert.Equal(problem, error.Problem);
        Assert.Contains(text, error.Message);
        Assert.Contains("1.2", error.Message);
        Assert.Equal(new Version(1, 2), error.Required);
        if (problem == DaemonVersionProblem.Invalid) { Assert.Null(error.Lowest); Assert.Null(error.Highest); }
        else { Assert.Equal(Version.Parse(minimum), error.Lowest); Assert.Equal(Version.Parse(highest), error.Highest); }
    }

    [Fact]
    public async Task ConnectIsDetachedAndUsesEscapedSavedName()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal(HttpMethod.Post, request.Method);
            Assert.Equal("/v1.2/connections/my%20web/connect", request.RequestUri!.AbsolutePath);
            using var body = JsonDocument.Parse(await request.Content!.ReadAsStringAsync(ct));
            Assert.True(body.RootElement.GetProperty("detach").GetBoolean());
            Assert.Equal("work", body.RootElement.GetProperty("server").GetString());
            Assert.False(body.RootElement.TryGetProperty("credential", out _));
            return Json("{\"name\":\"my web\",\"state\":\"connected\",\"requests\":42,\"new_field\":true}", HttpStatusCode.Created);
        }));
        var tunnel = await client.ConnectAsync("my web", "work");
        Assert.Equal(42, tunnel.Requests);
    }

    [Fact]
    public async Task DaemonErrorsKeepCodeAndFailedTunnel()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json(
            "{\"error\":\"No key\",\"error_code\":\"no_credential\",\"exit_code\":3,\"tunnel\":{\"name\":\"web\",\"state\":\"failed\"}}", HttpStatusCode.UnprocessableEntity))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.ConnectAsync("web"));
        Assert.Equal("no_credential", error.ErrorCode);
        Assert.Equal(3, error.ExitCode);
        Assert.Equal("web", error.Details.Tunnel!.Name);
    }

    [Fact]
    public async Task NonJsonErrorHasUsefulStatus()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json("not-json", HttpStatusCode.BadGateway))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.GetInfoAsync());
        Assert.Equal(HttpStatusCode.BadGateway, error.StatusCode);
        Assert.Contains("502", error.Message);
    }

    [Fact]
    public async Task NdjsonReadsAllLinesIncludingFinalLineWithoutNewlineAndDisposesResponse()
    {
        var content = new TrackedContent("\n{\"name\":\"demo\",\"ts\":\"2026-11-22T10:00:01Z\",\"text\":\"first\"}\n{\"name\":\"demo\",\"ts\":\"2026-11-22T10:00:02Z\",\"text\":\"second\"}");
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            Assert.Equal("/v1.2/tunnels/demo/logs?follow=true", request.RequestUri!.PathAndQuery);
            return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = content });
        }));
        var values = new List<LogLine>();
        await foreach (var value in client.FollowLogsAsync("demo")) values.Add(value);
        Assert.Equal(["first", "second"], values.Select(x => x.Text));
        Assert.True(content.WasDisposed);
    }

    [Fact]
    public async Task LeavingEventEnumerationDisposesSubscription()
    {
        var content = new TrackedContent("{\"type\":\"daemon\",\"action\":\"stopping\",\"time\":\"2026-11-22T10:00:01Z\"}\n");
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = content })));
        await foreach (var item in client.FollowEventsAsync()) { Assert.Equal("stopping", item.Action); break; }
        Assert.True(content.WasDisposed);
    }

    [Fact]
    public async Task EventSubscriptionIsEstablishedBeforeSnapshotAndDoesNotReadAhead()
    {
        var subscribed = false;
        var content = new TrackedContent("{\"type\":\"tunnel\",\"action\":\"state\",\"time\":\"2026-11-22T10:00:01Z\"}\n");
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            if (request.RequestUri!.AbsolutePath.EndsWith("/events"))
            {
                subscribed = true;
                return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = content });
            }
            Assert.True(subscribed);
            return Task.FromResult(Json("[]"));
        }));
        await using (var subscription = await client.SubscribeEventsAsync())
        {
            Assert.True(subscribed);
            Assert.False(content.WasDisposed);
            await client.GetTunnelsAsync();
            await foreach (var item in subscription.Events) Assert.Equal("state", item.Action);
            await Assert.ThrowsAsync<InvalidOperationException>(async () =>
            {
                await foreach (var _ in subscription.Events) { }
            });
        }
        Assert.True(content.WasDisposed);
    }

    [Fact]
    public async Task CancellationPropagatesToPendingStreamRequest()
    {
        using var cancellation = new CancellationTokenSource();
        var entered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        using var client = new DaemonClient(new Handler(async (_, ct) =>
        {
            entered.SetResult();
            await Task.Delay(Timeout.Infinite, ct);
            return Json("{}");
        }));
        var read = Task.Run(async () => { await foreach (var _ in client.FollowEventsAsync(cancellation.Token)) { } });
        await entered.Task.WaitAsync(TimeSpan.FromSeconds(5));
        cancellation.Cancel();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => read);
    }

    [Fact]
    public async Task AnswersUseSeparateEndpointAndNoPrivateKeyField()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal("/v1.2/logins/login_123/answer", request.RequestUri!.AbsolutePath);
            Assert.Equal("{\"answer\":\"ABCD-EFGH\"}", await request.Content!.ReadAsStringAsync(ct));
            return new HttpResponseMessage(HttpStatusCode.NoContent);
        }));
        await client.AnswerLoginAsync("login_123", "ABCD-EFGH");
    }

    [Fact]
    public async Task SavedServerWritesUseTheUserConfigEndpoints()
    {
        var seen = new List<string>();
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            var body = request.Content is null ? "" : await request.Content.ReadAsStringAsync(ct);
            seen.Add($"{request.Method} {request.RequestUri!.AbsolutePath} {body}");
            return request.Method == HttpMethod.Delete
                ? new HttpResponseMessage(HttpStatusCode.NoContent)
                : Json("{\"name\":\"my work\",\"host\":\"https://work.example\",\"current\":true,\"device_key\":\"none\"}", request.Method == HttpMethod.Post && request.RequestUri.AbsolutePath.EndsWith("/servers") ? HttpStatusCode.Created : HttpStatusCode.OK);
        }));
        Assert.Equal("my work", (await client.AddServerAsync("my work", "https://work.example")).Name);
        await client.UpdateServerAsync("my work", "https://new.example");
        Assert.True((await client.UseServerAsync("my work")).Current);
        Assert.Equal("my work", (await client.GetServerAsync("my work")).Name);
        await client.RemoveServerAsync("my work");
        Assert.Equal([
            "POST /v1.2/servers {\"name\":\"my work\",\"host\":\"https://work.example\"}",
            "PATCH /v1.2/servers/my%20work {\"host\":\"https://new.example\"}",
            "PUT /v1.2/current-server {\"server\":\"my work\"}",
            "GET /v1.2/servers/my%20work ",
            "DELETE /v1.2/servers/my%20work "], seen);
    }

    [Fact]
    public async Task SavedConnectionWritesSendEveryEditableField()
    {
        var seen = new List<(HttpMethod Method, string Path, JsonDocument? Body)>();
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            var text = request.Content is null ? null : await request.Content.ReadAsStringAsync(ct);
            seen.Add((request.Method, request.RequestUri!.AbsolutePath, text is null ? null : JsonDocument.Parse(text)));
            return request.Method == HttpMethod.Delete
                ? new HttpResponseMessage(HttpStatusCode.NoContent)
                : Json("{\"name\":\"web\",\"service_port\":3000,\"restart\":\"always\",\"inspect_max_entries\":5}", HttpStatusCode.Created);
        }));
        var request = new ConnectionRequest { Name = "web", App = "web", ServiceHost = "localhost", ServicePort = 3000, ServiceProtocol = "https", ServiceSni = "localhost", ServiceTlsVerify = true, Detach = true, Inspect = true, InspectMaxEntries = 5, InspectMaxMb = 2, Restart = "always" };
        var added = await client.AddConnectionAsync(request);
        Assert.Equal("always", added.Restart);
        Assert.Equal(5, added.InspectMaxEntries);
        await client.UpdateConnectionAsync("web", request with { Name = null });
        var fetched = await client.GetConnectionAsync("my web");
        await client.RemoveConnectionAsync("web");
        Assert.Equal((HttpMethod.Post, "/v1.2/connections"), (seen[0].Method, seen[0].Path));
        var body = seen[0].Body!.RootElement;
        foreach (var field in new[] { "name", "app", "service_host", "service_port", "service_protocol", "service_sni", "service_tls_verify", "detach", "inspect", "inspect_max_entries", "inspect_max_mb", "restart" })
            Assert.True(body.TryGetProperty(field, out _), field);
        // PUT replaces the connection named in the path; the body names the same one, never another.
        Assert.Equal((HttpMethod.Put, "/v1.2/connections/web"), (seen[1].Method, seen[1].Path));
        Assert.Equal("web", seen[1].Body!.RootElement.GetProperty("name").GetString());
        Assert.Equal((HttpMethod.Get, "/v1.2/connections/my%20web"), (seen[2].Method, seen[2].Path));
        Assert.Equal(("always", 5), (fetched.Restart, fetched.InspectMaxEntries));
        Assert.Equal((HttpMethod.Delete, "/v1.2/connections/web"), (seen[3].Method, seen[3].Path));
    }

    [Fact]
    public async Task RenameSendsOnlyTheNewNameToTheOldNamesRenamePath()
    {
        var seen = new List<string>();
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            seen.Add($"{request.Method} {request.RequestUri!.AbsolutePath} {await request.Content!.ReadAsStringAsync(ct)}");
            return Json("{\"name\":\"api v2\",\"service_port\":3000,\"restart\":\"always\"}");
        }));
        var renamed = await client.RenameConnectionAsync("my web", "api v2");
        Assert.Equal(["POST /v1.2/connections/my%20web/rename {\"name\":\"api v2\"}"], seen);
        Assert.Equal(("api v2", 3000, "always"), (renamed.Name, renamed.ServicePort, renamed.Restart));
    }

    [Theory]
    [InlineData(HttpStatusCode.Conflict, "tunnel_running")]
    [InlineData(HttpStatusCode.Conflict, "connection_exists")]
    [InlineData(HttpStatusCode.BadRequest, "bad_request")]
    [InlineData(HttpStatusCode.NotFound, "connection_not_found")]
    public async Task ARefusedRenameCarriesTheDaemonsCode(HttpStatusCode status, string code)
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json(
            $"{{\"error\":\"refused\",\"error_code\":\"{code}\",\"exit_code\":2}}", status))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.RenameConnectionAsync("web", "api"));
        Assert.Equal((status, code, "refused"), (error.StatusCode, error.ErrorCode, error.Message));
    }

    [Fact]
    public async Task InfoCarriesAuthoritativeConfigHome()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json(
            "{\"pid\":42,\"socket\":\"local-ipc\",\"config_home\":\"/home/test/.qalum\",\"tunnels\":0,\"idle_in_ms\":1000,\"subscribers\":0,\"version\":\"v0.8.0-dev\",\"since\":\"2026-11-28T10:00:00Z\"}"))));
        Assert.Equal("/home/test/.qalum", (await client.GetInfoAsync()).ConfigHome);
        Assert.Null(JsonSerializer.Deserialize<Status>("{\"pid\":42}", DaemonJson.Options)!.ConfigHome);
    }

    [Fact]
    public async Task DiagnosticsAreTheDoctorShapeFromTheDaemon()
    {
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            Assert.Equal((HttpMethod.Get, "/v1.2/diagnostics"), (request.Method, request.RequestUri!.AbsolutePath));
            return Task.FromResult(Json("[{\"check\":\"config\",\"status\":\"ok\",\"message\":\"readable\"},{\"check\":\"server:work\",\"status\":\"fail\",\"message\":\"unreachable\"}]"));
        }));
        var results = await client.GetDiagnosticsAsync();
        Assert.Equal(["ok", "fail"], results.Select(r => r.Status));
        Assert.Equal("server:work", results[1].Check);
    }

    [Fact]
    public async Task ConfigurationCredentialAndRemoteEventsAreRead()
    {
        var content = new TrackedContent(
            "{\"type\":\"config\",\"action\":\"changed\",\"resource\":\"servers\",\"time\":\"2026-11-28T10:00:01Z\"}\n" +
            "{\"type\":\"config\",\"action\":\"changed\",\"resource\":\"connections\",\"time\":\"2026-11-28T10:00:02Z\"}\n" +
            "{\"type\":\"credentials\",\"action\":\"changed\",\"time\":\"2026-11-28T10:00:03Z\"}\n" +
            "{\"type\":\"remote\",\"action\":\"changed\",\"time\":\"2026-11-28T10:00:04Z\"}\n");
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            Assert.Equal("/v1.2/events", request.RequestUri!.AbsolutePath);
            return Task.FromResult(new HttpResponseMessage(HttpStatusCode.OK) { Content = content });
        }));
        var events = new List<DaemonEvent>();
        await foreach (var item in client.FollowEventsAsync()) events.Add(item);
        Assert.Equal(["config/servers", "config/connections", "credentials/", "remote/"], events.Select(e => $"{e.Type}/{e.Resource}"));
        Assert.All(events, e => Assert.Equal("changed", e.Action));
    }

    [Fact]
    public async Task RemoteManagementSwitchKeepsTheEnabledSwitchAsItIs()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal((HttpMethod.Put, "/v1.2/remote/work"), (request.Method, request.RequestUri!.AbsolutePath));
            Assert.Equal("{\"enabled\":true,\"manage_connections\":true}", await request.Content!.ReadAsStringAsync(ct));
            return Json("{\"server\":\"work\",\"enabled\":true,\"paired\":true,\"state\":\"connected\",\"manage_connections\":true}");
        }));
        Assert.True((await client.SetRemoteManageConnectionsAsync("work", enabled: true, manageConnections: true)).ManageConnections);
    }

    [Fact]
    public async Task PipeEndpointMustBeLocal()
    {
        if (!OperatingSystem.IsWindows()) return;
        using var remote = new DaemonClient(@"\\remote\pipe\qalum-daemon-x");
        var error = await Assert.ThrowsAsync<HttpRequestException>(() => remote.GetInfoAsync());
        Assert.IsType<ArgumentException>(error.InnerException);
    }

    private static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK) =>
        new(status) { Content = new StringContent(json, Encoding.UTF8, "application/json") };

    private sealed class Handler(Func<HttpRequestMessage, CancellationToken, Task<HttpResponseMessage>> action) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) => action(request, ct);
    }

    private sealed class TrackedContent(string value) : StringContent(value)
    {
        public bool WasDisposed { get; private set; }
        protected override void Dispose(bool disposing) { WasDisposed = true; base.Dispose(disposing); }
    }
}
