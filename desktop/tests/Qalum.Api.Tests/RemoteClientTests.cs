using System.Net;
using System.Text.Json;
using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

public sealed class RemoteClientTests
{
    [Fact]
    public async Task RemoteStatusListAndEnableUseExistingDaemonRoutes()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal("qalum-daemon", request.RequestUri!.Host);
            if (request.Method == HttpMethod.Get)
            {
                Assert.Equal("/v1.2/remote", request.RequestUri.AbsolutePath);
                return Json("[{\"server\":\"work\",\"enabled\":false,\"paired\":true,\"state\":\"off\"}]");
            }
            Assert.Equal(HttpMethod.Put, request.Method);
            Assert.Equal("/v1.2/remote/work", request.RequestUri.AbsolutePath);
            Assert.Equal("{\"enabled\":true}", await request.Content!.ReadAsStringAsync(ct));
            return Json("{\"server\":\"work\",\"enabled\":true,\"paired\":true,\"state\":\"connecting\"}");
        }));
        Assert.True(Assert.Single(await client.GetRemoteAsync()).Paired);
        Assert.Equal("connecting", (await client.SetRemoteAsync("work", true)).State);
    }

    [Fact]
    public async Task PairingStreamsOnlyPublicApprovalAndOutcomeData()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal(HttpMethod.Post, request.Method);
            Assert.Equal("/v1.2/remote/work%20server/pairings", request.RequestUri!.AbsolutePath);
            Assert.Equal("{}", await request.Content!.ReadAsStringAsync(ct));
            return Json("{\"type\":\"approve\",\"url\":\"https://example.com/console/remote/pair?h=public\",\"code\":\"ABCD-EFGH\",\"expires_at\":\"2026-11-28T10:00:00Z\"}\n{\"type\":\"done\",\"device_id\":\"rd_test\"}\n");
        }));
        var events = new List<RemotePairingEvent>();
        await foreach (var message in client.PairRemoteAsync("work server")) events.Add(message);
        Assert.Equal(["approve", "done"], events.Select(x => x.Type));
        Assert.Equal("ABCD-EFGH", events[0].Code);
        Assert.Equal("rd_test", events[1].DeviceId);
        Assert.DoesNotContain("private", JsonSerializer.Serialize(events, DaemonJson.Options), StringComparison.OrdinalIgnoreCase);
    }

    [Fact]
    public async Task GlobalConnectionPermissionNamesAreEscapedAndAllowanceIsExplicit()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            if (request.Method == HttpMethod.Get)
            {
                Assert.Equal("/v1.2/remote/work/connections", request.RequestUri!.AbsolutePath);
                return Json("[{\"name\":\"web api\",\"service_host\":\"127.0.0.1\",\"service_port\":3000,\"service_protocol\":\"http\",\"allowed\":false,\"available\":true}]");
            }
            Assert.Equal(HttpMethod.Put, request.Method);
            Assert.Equal("/v1.2/remote/work/connections/web%20api", request.RequestUri!.AbsolutePath);
            Assert.Equal("{\"allowed\":true}", await request.Content!.ReadAsStringAsync(ct));
            return Json("{\"name\":\"web api\",\"service_host\":\"127.0.0.1\",\"service_port\":3000,\"service_protocol\":\"http\",\"allowed\":true,\"available\":true}");
        }));
        var saved = Assert.Single(await client.GetRemoteConnectionsAsync("work"));
        Assert.False(saved.Allowed);
        Assert.True(saved.Available);
        Assert.True((await client.SetRemoteConnectionAsync("work", saved.Name, true)).Allowed);
    }

    [Fact]
    public async Task PairingPrerequisiteFailuresKeepDaemonErrorCode()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json("{\"error\":\"Device login required\",\"error_code\":\"no_credential\",\"exit_code\":3}", HttpStatusCode.UnprocessableEntity))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(async () =>
        {
            await foreach (var _ in client.PairRemoteAsync("work")) { }
        });
        Assert.Equal("no_credential", error.ErrorCode);
    }

    [Fact]
    public async Task CancelPairingCancelsPendingDaemonStream()
    {
        using var cancellation = new CancellationTokenSource();
        var entered = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        using var client = new DaemonClient(new Handler(async (_, ct) =>
        {
            entered.SetResult();
            await Task.Delay(Timeout.Infinite, ct);
            return Json("{}");
        }));
        var run = Task.Run(async () => { await foreach (var _ in client.PairRemoteAsync("work", cancellation.Token)) { } });
        await entered.Task.WaitAsync(TimeSpan.FromSeconds(5));
        cancellation.Cancel();
        await Assert.ThrowsAnyAsync<OperationCanceledException>(() => run);
    }

    private static HttpResponseMessage Json(string text, HttpStatusCode code = HttpStatusCode.OK) => new(code) { Content = new StringContent(text) };
    private sealed class Handler(Func<HttpRequestMessage, CancellationToken, Task<HttpResponseMessage>> send) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) => send(request, ct);
    }
}
