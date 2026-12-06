using System.Diagnostics;
using System.Net;
using System.Threading.Channels;
using Qalum.Api;
using Xunit;

namespace Qalum.Api.Tests;

/// <summary>
/// The daemon API 1.2 round trip against a real daemon in a unique, empty config home. The test starts
/// that daemon with the repo-built CLI named by QALUM_DESKTOP_TEST_CLI; that is test tooling only,
/// Desktop itself never runs the CLI. Desktop finds the daemon by D8 alone, as it does in production.
/// </summary>
public sealed class RealDaemonTests
{
    [RealDaemonFact]
    public async Task DesktopFindsTheDaemonByRuleAndRoundTripsEveryConfigurationRoute()
    {
        var executable = Environment.GetEnvironmentVariable("QALUM_DESKTOP_TEST_CLI")!;
        var directory = Path.Combine(Path.GetTempPath(), "qalum-desktop-test-" + Guid.NewGuid().ToString("N")[..12]);
        Directory.CreateDirectory(directory);
        var environment = new Dictionary<string, string?> { ["QALUM_CONFIG_HOME"] = directory, ["QALUM_HOST"] = null, ["QALUM_TOKEN"] = null };
        var endpoint = DaemonEndpoint.Resolve(name => environment.TryGetValue(name, out var value) ? value : Environment.GetEnvironmentVariable(name),
            OperatingSystem.IsWindows(), OperatingSystem.IsLinux() ? 107 : 103);
        DaemonClient? client = null;
        var daemonPid = 0;
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(60));
        try
        {
            await RunCliAsync(executable, environment, timeout.Token, "daemon", "start");
            client = new DaemonClient(endpoint.Address);
            await client.NegotiateAsync(timeout.Token);
            Assert.Equal("1.2", client.ApiVersion);
            var info = await client.GetInfoAsync(timeout.Token);
            daemonPid = info.Pid;
            Assert.Equal(endpoint.ConfigHome, info.ConfigHome);

            var events = Channel.CreateUnbounded<DaemonEvent>();
            using var following = CancellationTokenSource.CreateLinkedTokenSource(timeout.Token);
            await using var subscription = await client.SubscribeEventsAsync(following.Token);
            var reader = Task.Run(async () =>
            {
                try { await foreach (var item in subscription.Events.WithCancellation(following.Token)) events.Writer.TryWrite(item); }
                catch (OperationCanceledException) { }
            });

            // Servers: add, change host, make default, read back, remove.
            var added = await client.AddServerAsync("work", "https://work.example.com", ct: timeout.Token);
            Assert.Equal(("work", "https://work.example.com"), (added.Name, added.Host));
            await ExpectEventAsync(events, e => e is { Type: "config", Resource: "servers" }, timeout.Token);
            var conflict = await Assert.ThrowsAsync<DaemonApiException>(() => client.AddServerAsync("work", "https://other.example.com", ct: timeout.Token));
            Assert.Equal(("server_exists", HttpStatusCode.Conflict), (conflict.ErrorCode, conflict.StatusCode));
            Assert.Equal("https://new.example.com", (await client.UpdateServerAsync("work", "https://new.example.com", ct: timeout.Token)).Host);
            Assert.True((await client.UseServerAsync("work", ct: timeout.Token)).Current);
            Assert.True((await client.GetServerAsync("work", ct: timeout.Token)).Current);

            // Saved connections: create, read every field back, replace, refuse a duplicate, delete.
            var request = new ConnectionRequest { Name = "web", ServicePort = 3000, Restart = "always", Inspect = true, InspectMaxEntries = 5, InspectMaxMb = 2 };
            Assert.Equal("web", (await client.AddConnectionAsync(request, ct: timeout.Token)).Name);
            await ExpectEventAsync(events, e => e is { Type: "config", Resource: "connections" }, timeout.Token);
            var saved = await client.GetConnectionAsync("web", ct: timeout.Token);
            Assert.Equal((3000, "always", true, 5, 2), (saved.ServicePort, saved.Restart, saved.Inspect, saved.InspectMaxEntries, saved.InspectMaxMb));
            var duplicate = await Assert.ThrowsAsync<DaemonApiException>(() => client.AddConnectionAsync(request, ct: timeout.Token));
            Assert.Equal("connection_exists", duplicate.ErrorCode);
            var replaced = await client.UpdateConnectionAsync("web", request with { ServicePort = 4000, Restart = "no", Inspect = false, InspectMaxEntries = 0, InspectMaxMb = 0 }, ct: timeout.Token);
            Assert.Equal(4000, replaced.ServicePort);
            Assert.Equal(4000, Assert.Single(await client.GetConnectionsAsync(ct: timeout.Token)).ServicePort);
            // Rename (V5): only the name changes; a name already taken is refused.
            var renamed = await client.RenameConnectionAsync("web", "api", ct: timeout.Token);
            Assert.Equal(("api", 4000), (renamed.Name, renamed.ServicePort));
            Assert.Equal("api", Assert.Single(await client.GetConnectionsAsync(ct: timeout.Token)).Name);
            Assert.Equal("web", (await client.AddConnectionAsync(request, ct: timeout.Token)).Name);
            var taken = await Assert.ThrowsAsync<DaemonApiException>(() => client.RenameConnectionAsync("api", "web", ct: timeout.Token));
            Assert.Equal(("connection_exists", HttpStatusCode.Conflict), (taken.ErrorCode, taken.StatusCode));
            await client.RemoveConnectionAsync("api", ct: timeout.Token);
            await client.RemoveConnectionAsync("web", ct: timeout.Token);
            Assert.Empty(await client.GetConnectionsAsync(ct: timeout.Token));
            var missing = await Assert.ThrowsAsync<DaemonApiException>(() => client.GetConnectionAsync("web", ct: timeout.Token));
            Assert.Equal(("connection_not_found", HttpStatusCode.NotFound), (missing.ErrorCode, missing.StatusCode));

            // Credentials and diagnostics are the daemon's; a server without a key has nothing to remove.
            var credential = Assert.Single(await client.GetCredentialsAsync(timeout.Token));
            Assert.Equal(("work", false), (credential.Server, credential.Stored));
            Assert.False((await client.LogoutAsync("work", ct: timeout.Token)).Removed);
            var diagnostics = await client.GetDiagnosticsAsync(timeout.Token);
            Assert.NotEmpty(diagnostics);
            Assert.All(diagnostics, d => Assert.False(string.IsNullOrEmpty(d.Check) || string.IsNullOrEmpty(d.Status)));

            await client.RemoveServerAsync("work", ct: timeout.Token);
            var gone = await Assert.ThrowsAsync<DaemonApiException>(() => client.GetServerAsync("work", ct: timeout.Token));
            Assert.Equal(("server_not_found", HttpStatusCode.NotFound), (gone.ErrorCode, gone.StatusCode));

            following.Cancel();
            await reader;
        }
        finally
        {
            // Only this test's daemon is stopped; never the user's.
            client ??= new DaemonClient(endpoint.Address);
            try { await client.ShutdownAsync(); } catch (Exception) { }
            client.Dispose();
            if (daemonPid > 0) await WaitForExitAsync(daemonPid);
            try { Directory.Delete(directory, recursive: true); } catch (IOException) { }
        }
    }

    [RealDaemonFact]
    public async Task DesktopSubscriptionPausesIdleAndLeavingKeepsTheSharedDaemon()
    {
        var executable = Environment.GetEnvironmentVariable("QALUM_DESKTOP_TEST_CLI")!;
        var directory = Path.Combine(Path.GetTempPath(), "qalum-desktop-test-" + Guid.NewGuid().ToString("N")[..12]);
        Directory.CreateDirectory(directory);
        // QALUM_HOST is only AUTH-092's server: an endpoint-shaped value moves neither the daemon the CLI
        // starts nor where Desktop looks for it; both still meet at the configuration directory's endpoint.
        var elsewhere = OperatingSystem.IsWindows() ? "npipe:////./pipe/qalum-desktop-test-elsewhere" : "unix:///tmp/qalum-desktop-test-elsewhere.sock";
        var environment = new Dictionary<string, string?> { ["QALUM_CONFIG_HOME"] = directory, ["QALUM_HOST"] = elsewhere, ["QALUM_TOKEN"] = null };
        var endpoint = DaemonEndpoint.Resolve(name => environment.TryGetValue(name, out var value) ? value : Environment.GetEnvironmentVariable(name),
            OperatingSystem.IsWindows(), OperatingSystem.IsLinux() ? 107 : 103);
        DaemonClient? client = null;
        var daemonPid = 0;
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(60));
        try
        {
            await RunCliAsync(executable, environment, timeout.Token, "daemon", "start");
            client = new DaemonClient(endpoint.Address);
            await client.NegotiateAsync(timeout.Token);
            daemonPid = (await client.GetInfoAsync(timeout.Token)).Pid;
            using (var subscription = CancellationTokenSource.CreateLinkedTokenSource(timeout.Token))
            {
                await using var established = await client.SubscribeEventsAsync(subscription.Token);
                var subscribed = await client.GetInfoAsync(timeout.Token);
                Assert.Equal((1, "subscribers", -1), (subscribed.Subscribers, subscribed.IdlePaused, subscribed.IdleInMs));
                subscription.Cancel();
            }
            // A desktop that leaves only closes its connection; the daemon stays for the CLI.
            client.Dispose();
            client = new DaemonClient(endpoint.Address);
            await client.NegotiateAsync(timeout.Token);
            Assert.Equal(daemonPid, (await client.GetInfoAsync(timeout.Token)).Pid);
        }
        finally
        {
            client ??= new DaemonClient(endpoint.Address);
            try { await client.ShutdownAsync(); } catch (Exception) { }
            client.Dispose();
            if (daemonPid > 0) await WaitForExitAsync(daemonPid);
            try { Directory.Delete(directory, recursive: true); } catch (IOException) { }
        }
    }

    private static async Task ExpectEventAsync(Channel<DaemonEvent> events, Func<DaemonEvent, bool> match, CancellationToken ct)
    {
        using var deadline = CancellationTokenSource.CreateLinkedTokenSource(ct);
        deadline.CancelAfter(TimeSpan.FromSeconds(10));
        while (true)
            if (match(await events.Reader.ReadAsync(deadline.Token))) return;
    }

    private static async Task RunCliAsync(string executable, IReadOnlyDictionary<string, string?> environment, CancellationToken ct, params string[] arguments)
    {
        var info = new ProcessStartInfo(executable)
        {
            UseShellExecute = false, CreateNoWindow = true,
            RedirectStandardOutput = true, RedirectStandardError = true,
            WorkingDirectory = Path.GetTempPath()
        };
        foreach (var argument in arguments) info.ArgumentList.Add(argument);
        foreach (var (name, value) in environment)
            if (value is null) info.Environment.Remove(name); else info.Environment[name] = value;
        using var process = Process.Start(info)!;
        var stderr = process.StandardError.ReadToEndAsync(ct);
        _ = process.StandardOutput.ReadToEndAsync(ct);
        await process.WaitForExitAsync(ct);
        Assert.True(process.ExitCode == 0, $"qalum {string.Join(' ', arguments)} exited {process.ExitCode}: {await stderr}");
    }

    private static async Task WaitForExitAsync(int pid)
    {
        try
        {
            using var process = Process.GetProcessById(pid);
            using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(10));
            try { await process.WaitForExitAsync(deadline.Token); }
            catch (OperationCanceledException) { process.Kill(); }
        }
        catch (ArgumentException) { } // already gone
    }

    private sealed class RealDaemonFactAttribute : FactAttribute
    {
        public RealDaemonFactAttribute()
        {
            if (string.IsNullOrWhiteSpace(Environment.GetEnvironmentVariable("QALUM_DESKTOP_TEST_CLI")))
                Skip = "Set QALUM_DESKTOP_TEST_CLI to the absolute repo-built CLI path for real IPC integration.";
        }
    }
}
