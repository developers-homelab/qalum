using System.Threading.Channels;
using Avalonia.Headless.XUnit;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class RemoteViewModelTests
{
    [AvaloniaFact]
    public async Task RemoteEnableAndDisableRequireConfirmationAndKeepPairing()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.RemoteStatuses.Add(new RemoteStatus { Server = "work", Paired = true, Enabled = false, State = "off", DeviceId = "rd_work" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("remote");
        Assert.True(vm.RemotePage);
        Assert.True(vm.SelectedRemote!.CanSwitchRemote);
        Assert.False(vm.SelectedRemote.RemoteSwitch);
        Assert.False(await vm.SetRemoteAsync(vm.SelectedRemote, true));
        Assert.Empty(workspace.Api.RemoteSwitches);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        Assert.True(await vm.SetRemoteAsync(vm.SelectedRemote, true));
        Assert.Equal(("work", true), Assert.Single(workspace.Api.RemoteSwitches));
        Assert.True(vm.SelectedRemote!.Enabled);
        Assert.True(vm.SelectedRemote.RemoteSwitch);
        await vm.SetRemoteAsync(vm.SelectedRemote, false);
        Assert.True(vm.SelectedRemote!.Paired);
        Assert.False(vm.SelectedRemote.Enabled);
        Assert.False(vm.SelectedRemote.RemoteSwitch);
        Assert.True(vm.SelectedRemote.CanSwitchRemote);
        Assert.Equal(0, workspace.Api.ShutdownCount);
    }

    [AvaloniaFact]
    public async Task RemotePermissionsBelongToSelectedServerAndUnavailableTargetsCannotBeAllowed()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.RemotePermissions["work"] =
        [
            new() { Name = "web", ServiceHost = "127.0.0.1", ServicePort = 3000, ServiceProtocol = "http", Allowed = false, Available = true },
            new() { Name = "automatic", ServicePort = 0, ServiceProtocol = "http", Allowed = false, Available = false, Reason = "auto needs local config" }
        ];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var web = vm.RemotePermissions.Single(x => x.Name == "web");
        Assert.True(await vm.SetPermissionAsync(web, true));
        Assert.Equal(("work", "web", true), Assert.Single(workspace.Api.PermissionChanges));
        web = vm.RemotePermissions.Single(x => x.Name == "web");
        Assert.True(web.Allowed);
        Assert.False(await vm.SetPermissionAsync(web, false)); // deny confirmation by default
        Assert.Single(workspace.Api.PermissionChanges);
        Assert.True(vm.RemotePermissions.Single(x => x.Name == "web").Allowed);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        Assert.True(await vm.SetPermissionAsync(web, false));
        Assert.False(vm.RemotePermissions.Single(x => x.Name == "web").Allowed);
        var automatic = vm.RemotePermissions.Single(x => x.Name == "automatic");
        Assert.False(automatic.CanChange);
        Assert.Contains("local config", automatic.Reason);
        Assert.False(await vm.SetPermissionAsync(automatic, true));
        Assert.Equal(2, workspace.Api.PermissionChanges.Count);
    }

    [AvaloniaFact]
    public async Task PairingShowsPublicApprovalDataAndDoesNotEnableRemoteAutomatically()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.PairingMessages = Channel.CreateUnbounded<RemotePairingEvent>();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var pairing = vm.PairRemoteAsync(vm.SelectedRemote);
        await workspace.Api.PairingStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        await workspace.Api.PairingMessages.Writer.WriteAsync(new RemotePairingEvent { Type = "approve", Url = "https://work.example.com/console/remote/pair", Code = "ABCD-EFGH", ExpiresAt = DateTimeOffset.UtcNow.AddMinutes(5) });
        await UntilAsync(() => vm.PairingQr is not null);
        Assert.True(vm.PairingOpen);
        Assert.True(vm.PairingRunning);
        Assert.Equal("ABCD-EFGH", vm.PairingCode);
        Assert.Equal("https://work.example.com/console/remote/pair", vm.PairingUrl);
        await workspace.Api.PairingMessages.Writer.WriteAsync(new RemotePairingEvent { Type = "done", DeviceId = "rd_work" });
        workspace.Api.PairingMessages.Writer.Complete();
        await pairing.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.True(vm.SelectedRemote!.Paired);
        Assert.False(vm.SelectedRemote.Enabled);
        Assert.False(vm.PairingRunning);
        Assert.Empty(workspace.Api.RemoteSwitches);
        Assert.Contains("配對完成", vm.PairingStatus);
    }

    [AvaloniaFact]
    public async Task CancellingPairingLeavesDaemonAndOtherTunnelsRunning()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.PairingMessages = Channel.CreateUnbounded<RemotePairingEvent>();
        workspace.Api.Tunnels = [new TunnelInfo { Name = "other", State = "connected", Server = "work" }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var pairing = vm.PairRemoteAsync(vm.SelectedRemote);
        await workspace.Api.PairingStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        vm.CancelPairing();
        await pairing.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.True(workspace.Api.PairingWasCancelled);
        Assert.False(vm.PairingOpen);
        Assert.False(vm.PairingRunning);
        Assert.True(vm.Online);
        Assert.Equal("connected", Assert.Single(vm.VisibleTunnels).State);
        Assert.Empty(workspace.Api.Disconnects);
        Assert.Equal(0, workspace.Api.ShutdownCount);
    }

    [Fact]
    public void RemoteRowDistinguishesPairingStateFromChannelState()
    {
        var server = new ServerInfo { Name = "work", Host = "https://work.example.com" };
        Assert.True(new RemoteRow(server, null).NeedsPairing);
        var retrying = new RemoteRow(server, new RemoteStatus { Server = "work", Enabled = true, Paired = true, State = "retrying", LastError = "offline" });
        Assert.False(retrying.NeedsPairing);
        Assert.True(retrying.RemoteSwitch);
        Assert.True(retrying.HasError);
        Assert.Equal("重新連線中", retrying.StateLabel);
    }

    private static TestWorkspace CreateWorkspace()
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "approved" }];
        return workspace;
    }
    private static async Task UntilAsync(Func<bool> condition)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!condition()) await Task.Delay(10, timeout.Token);
    }
}
