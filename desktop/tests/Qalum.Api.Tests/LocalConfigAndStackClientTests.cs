using System.Net;
using System.Text;
using System.Text.Json;
using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

/// <summary>API 1.2: directories (`dir`, `scope`, `/local-config`), automatic-port candidates and stacks, on the wire.</summary>
public sealed class LocalConfigAndStackClientTests
{
    private static readonly string Root = Path.Combine(Path.GetTempPath(), "qalum shop");
    private static readonly string EscapedRoot = Uri.EscapeDataString(Root);

    [Fact]
    public async Task ADirectoryAndAScopeTravelAsTheQueryOfEveryConfigurationRoute()
    {
        var seen = new List<string>();
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            var body = request.Content is null ? "" : await request.Content.ReadAsStringAsync(ct);
            seen.Add($"{request.Method} {request.RequestUri!.PathAndQuery} {body}".TrimEnd());
            var path = request.RequestUri.AbsolutePath;
            return request.Method == HttpMethod.Delete ? new HttpResponseMessage(HttpStatusCode.NoContent)
                : request.Method == HttpMethod.Get && (path.EndsWith("/connections") || path.EndsWith("/servers")) ? Json("[]")
                : path.Contains("/servers") || path.EndsWith("/current-server") ? Json("{\"name\":\"work\",\"host\":\"https://w\",\"device_key\":\"none\"}")
                : Json("{\"name\":\"web\",\"service_port\":0}");
        }));
        await client.GetConnectionsAsync(ConfigTarget.Merged(Root));
        await client.GetServersAsync(ConfigTarget.Global(Root));
        await client.GetConnectionAsync("web", ConfigTarget.Local(Root));
        await client.AddConnectionAsync(new ConnectionRequest { Name = "web", ServiceAuto = true, ServiceDir = "web" }, ConfigTarget.Local(Root));
        await client.UpdateConnectionAsync("web", new ConnectionRequest { ServicePort = 3000 }, ConfigTarget.Global(Root));
        await client.RenameConnectionAsync("web", "api", ConfigTarget.Local(Root));
        await client.RemoveConnectionAsync("api", ConfigTarget.Local(Root));
        await client.AddServerAsync("work", "https://w", ConfigTarget.Local(Root));
        await client.UpdateServerAsync("work", "https://x", ConfigTarget.Local(Root));
        await client.UseServerAsync("work", ConfigTarget.Local(Root));
        await client.RemoveServerAsync("work", ConfigTarget.Global(Root));
        await client.GetServerAsync("work", ConfigTarget.Local(Root));
        // Without a target the routes stay as in 1.1: the user config only.
        await client.GetConnectionsAsync();
        Assert.Equal([
            $"GET /v1.2/connections?dir={EscapedRoot}",
            $"GET /v1.2/servers?dir={EscapedRoot}&scope=global",
            $"GET /v1.2/connections/web?dir={EscapedRoot}&scope=local",
            $"POST /v1.2/connections?dir={EscapedRoot}&scope=local {{\"name\":\"web\",\"service_port\":0,\"service_auto\":true,\"service_dir\":\"web\"}}",
            $"PUT /v1.2/connections/web?dir={EscapedRoot}&scope=global {{\"name\":\"web\",\"service_port\":3000}}",
            $"POST /v1.2/connections/web/rename?dir={EscapedRoot}&scope=local {{\"name\":\"api\"}}",
            $"DELETE /v1.2/connections/api?dir={EscapedRoot}&scope=local",
            $"POST /v1.2/servers?dir={EscapedRoot}&scope=local {{\"name\":\"work\",\"host\":\"https://w\"}}",
            $"PATCH /v1.2/servers/work?dir={EscapedRoot}&scope=local {{\"host\":\"https://x\"}}",
            $"PUT /v1.2/current-server?dir={EscapedRoot}&scope=local {{\"server\":\"work\"}}",
            $"DELETE /v1.2/servers/work?dir={EscapedRoot}&scope=global",
            $"GET /v1.2/servers/work?dir={EscapedRoot}&scope=local",
            "GET /v1.2/connections"], seen);
    }

    [Fact]
    public void ATargetNeedsAnAbsoluteDirectory()
    {
        Assert.Throws<ArgumentException>(() => ConfigTarget.Merged("relative/shop"));
        Assert.Throws<ArgumentException>(() => ConfigTarget.Local(" "));
        Assert.Equal("", ConfigTarget.User.Query());
    }

    [Fact]
    public async Task TheLocalConfigIsFoundByWalkingUpAndCreatedByInit()
    {
        var seen = new List<string>();
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            seen.Add($"{request.Method} {request.RequestUri!.PathAndQuery} {(request.Content is null ? "" : await request.Content.ReadAsStringAsync(ct))}".TrimEnd());
            return Json($"{{\"root\":{JsonSerializer.Serialize(Root)},\"file\":{JsonSerializer.Serialize(Path.Combine(Root, ".qalum", "config"))}}}",
                request.Method == HttpMethod.Post ? HttpStatusCode.Created : HttpStatusCode.OK);
        }));
        var found = await client.FindLocalConfigAsync(Path.Combine(Root, "web"));
        Assert.Equal(Root, found.Root);
        var created = await client.InitLocalConfigAsync(new LocalConfigInitRequest { Dir = Root });
        Assert.EndsWith(Path.Combine(".qalum", "config"), created.File);
        Assert.Equal([
            $"GET /v1.2/local-config?dir={Uri.EscapeDataString(Path.Combine(Root, "web"))}",
            $"POST /v1.2/local-config {{\"dir\":{JsonSerializer.Serialize(Root)}}}"], seen);
    }

    [Theory]
    [InlineData(HttpStatusCode.NotFound, "local_config_not_found")]
    [InlineData(HttpStatusCode.Conflict, "local_config_exists")]
    [InlineData(HttpStatusCode.BadRequest, "bad_request")]
    public async Task ARefusedLocalConfigCarriesTheDaemonsCode(HttpStatusCode status, string code)
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json($"{{\"error\":\"refused\",\"error_code\":\"{code}\",\"exit_code\":2}}", status))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.InitLocalConfigAsync(new LocalConfigInitRequest { Dir = Root }));
        Assert.Equal((status, code), (error.StatusCode, error.ErrorCode));
    }

    [Fact]
    public async Task AFolderConnectIsDetachedAndCarriesTheChosenPid()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal($"/v1.2/connections/web/connect?dir={EscapedRoot}", request.RequestUri!.PathAndQuery);
            Assert.Equal("{\"detach\":true,\"pid\":777}", await request.Content!.ReadAsStringAsync(ct));
            return Json("{\"name\":\"web\",\"state\":\"connected\",\"scope\":\"local\",\"dir\":\"/home/me/shop\",\"local_auto\":true}", HttpStatusCode.Created);
        }));
        var tunnel = await client.ConnectAsync("web", target: ConfigTarget.Merged(Root), pid: 777);
        Assert.Equal(("local", "/home/me/shop"), (tunnel.Scope, tunnel.Dir));
    }

    [Fact]
    public async Task SeveralAutomaticPortCandidatesComeBackWithTheRefusal()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json(
            "{\"error\":\"2 servers listen\",\"error_code\":\"auto_port_ambiguous\",\"exit_code\":2,\"connection\":\"web\"," +
            "\"candidates\":[{\"port\":5173,\"host\":\"127.0.0.1\",\"pid\":777,\"process\":\"node\",\"cwd\":\"/home/me/shop/web\"},{\"port\":9229,\"pid\":778}]}", HttpStatusCode.Conflict))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.ConnectAsync("web", target: ConfigTarget.Merged(Root)));
        Assert.Equal("auto_port_ambiguous", error.ErrorCode);
        Assert.Equal("web", error.Details.Connection);
        Assert.Equal([(5173, 777, "node", "/home/me/shop/web"), (9229, 778, null, null)],
            error.Details.Candidates!.Select(c => (c.Port, c.Pid, c.Process, c.Cwd)));
    }

    [Fact]
    public async Task StacksAreListedAddedUpDownAndRemovedOnTheirRoutes()
    {
        var seen = new List<string>();
        const string stack = "{\"name\":\"shop\",\"file\":\"/home/me/shop/qalum-compose.yaml\",\"dir\":\"/home/me/shop\",\"connections\":[{\"name\":\"web\",\"tunnel_name\":\"shop-web\",\"state\":\"connected\",\"profiles\":[\"debug\"],\"tunnel\":{\"name\":\"shop-web\",\"state\":\"connected\",\"stack\":\"shop\",\"stack_connection\":\"web\"}}]}";
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            seen.Add($"{request.Method} {request.RequestUri!.PathAndQuery} {(request.Content is null ? "" : await request.Content.ReadAsStringAsync(ct))}".TrimEnd());
            return request.Method == HttpMethod.Get ? Json($"[{stack}]") : Json(stack, request.Method == HttpMethod.Post && request.RequestUri.AbsolutePath.EndsWith("/stacks") ? HttpStatusCode.Created : HttpStatusCode.OK);
        }));
        var listed = Assert.Single(await client.GetStacksAsync());
        Assert.Equal(("shop", "shop-web", "web"), (listed.Name, listed.Connections[0].TunnelName, listed.Connections[0].Tunnel!.StackConnection));
        await client.AddStackAsync(new StackRequest { File = "/home/me/shop/qalum-compose.yaml" });
        // Desktop's up is always detached, whatever the request says.
        await client.UpStackAsync("shop", new StackUpRequest { Profiles = ["debug"], Pids = new() { ["web"] = 777 }, Detach = false });
        await client.DownStackAsync("shop");
        await client.RemoveStackAsync("shop");
        Assert.Equal([
            "GET /v1.2/stacks",
            "POST /v1.2/stacks {\"file\":\"/home/me/shop/qalum-compose.yaml\"}",
            "POST /v1.2/stacks/shop/up {\"profiles\":[\"debug\"],\"detach\":true,\"pids\":{\"web\":777}}",
            "POST /v1.2/stacks/shop/down {}",
            "DELETE /v1.2/stacks/shop"], seen);
    }

    [Theory]
    [InlineData(HttpStatusCode.Conflict, "stack_exists")]
    [InlineData(HttpStatusCode.BadRequest, "stack_invalid")]
    [InlineData(HttpStatusCode.NotFound, "stack_file_not_found")]
    public async Task ARefusedStackCarriesTheDaemonsCode(HttpStatusCode status, string code)
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json($"{{\"error\":\"refused\",\"error_code\":\"{code}\",\"exit_code\":2}}", status))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.AddStackAsync(new StackRequest { File = "/x/qalum-compose.yaml" }));
        Assert.Equal((status, code), (error.StatusCode, error.ErrorCode));
    }

    [Fact]
    public void AConnectionOfALocalConfigReadsItsSourceAndAutomaticPort()
    {
        var connection = JsonSerializer.Deserialize<Connection>(
            "{\"name\":\"web\",\"source\":\"/home/me/shop/.qalum/config\",\"service_port\":0,\"service_auto\":true,\"service_dir\":\"web\",\"service_port_range\":\"5173-5199\"}", DaemonJson.Options)!;
        Assert.Equal(("/home/me/shop/.qalum/config", true, "web", "5173-5199"), (connection.Source, connection.ServiceAuto, connection.ServiceDir, connection.ServicePortRange));
        var server = JsonSerializer.Deserialize<ServerInfo>("{\"name\":\"work\",\"host\":\"https://w\",\"source\":\"user\",\"device_key\":\"approved\"}", DaemonJson.Options)!;
        Assert.Equal("user", server.Source);
    }

    private static HttpResponseMessage Json(string json, HttpStatusCode status = HttpStatusCode.OK) =>
        new(status) { Content = new StringContent(json, Encoding.UTF8, "application/json") };

    private sealed class Handler(Func<HttpRequestMessage, CancellationToken, Task<HttpResponseMessage>> action) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) => action(request, ct);
    }
}
