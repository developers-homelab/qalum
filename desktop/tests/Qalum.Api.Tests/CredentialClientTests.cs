using System.Net;
using System.Text.Json;
using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

public sealed class CredentialClientTests
{
    [Fact]
    public async Task CredentialListCarriesAccountAndPublicMetadataOnly()
    {
        using var client = new DaemonClient(new Handler((request, _) =>
        {
            Assert.Equal(HttpMethod.Get, request.Method);
            Assert.Equal("/v1.2/credentials", request.RequestUri!.AbsolutePath);
            return Task.FromResult(Json("[{\"server\":\"work\",\"host\":\"https://example.com\",\"stored\":true,\"state\":\"approved\",\"kind\":\"device_key\",\"key_id\":\"key-public-id\",\"fingerprint\":\"SHA256:public\",\"account\":{\"id\":\"account-1\",\"name\":\"alice\",\"display_name\":\"Alice\"}}]"));
        }));
        var credential = Assert.Single(await client.GetCredentialsAsync());
        Assert.True(credential.Stored);
        Assert.Equal("approved", credential.State);
        Assert.Equal("Alice", credential.Account!.DisplayName);
        Assert.Equal("SHA256:public", credential.Fingerprint);
        Assert.DoesNotContain("private", JsonSerializer.Serialize(credential, DaemonJson.Options), StringComparison.OrdinalIgnoreCase);
        Assert.DoesNotContain("token", JsonSerializer.Serialize(credential, DaemonJson.Options), StringComparison.OrdinalIgnoreCase);
    }

    [Fact]
    public async Task LogoutIsScopedToOneEscapedServerAndKeepsRevocationWarning()
    {
        using var client = new DaemonClient(new Handler(async (request, ct) =>
        {
            Assert.Equal(HttpMethod.Delete, request.Method);
            Assert.Equal("/v1.2/credentials/work%20server", request.RequestUri!.AbsolutePath);
            Assert.Null(request.Content);
            await Task.CompletedTask;
            return Json("{\"server\":\"work server\",\"removed\":true,\"revoked\":false,\"server_clear\":false,\"warning\":\"server unavailable; revoke in console\"}");
        }));
        var result = await client.LogoutAsync("work server");
        Assert.True(result.Removed);
        Assert.False(result.Revoked);
        Assert.False(result.ServerClear);
        Assert.Contains("revoke in console", result.Warning);
    }

    [Fact]
    public async Task ConcurrentCredentialFlowRefusalPreservesBusyCode()
    {
        using var client = new DaemonClient(new Handler((_, _) => Task.FromResult(Json("{\"error\":\"credential login in progress\",\"error_code\":\"credential_busy\",\"exit_code\":2}", HttpStatusCode.Conflict))));
        var error = await Assert.ThrowsAsync<DaemonApiException>(() => client.LogoutAsync("work"));
        Assert.Equal("credential_busy", error.ErrorCode);
        Assert.Equal(HttpStatusCode.Conflict, error.StatusCode);
    }

    private static HttpResponseMessage Json(string body, HttpStatusCode status = HttpStatusCode.OK) => new(status) { Content = new StringContent(body) };
    private sealed class Handler(Func<HttpRequestMessage, CancellationToken, Task<HttpResponseMessage>> send) : HttpMessageHandler
    {
        protected override Task<HttpResponseMessage> SendAsync(HttpRequestMessage request, CancellationToken ct) => send(request, ct);
    }
}
