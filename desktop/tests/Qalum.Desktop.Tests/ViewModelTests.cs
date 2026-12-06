using Avalonia.Headless.XUnit;
using Qalum.Api;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class ViewModelTests
{
    [AvaloniaFact]
    public async Task OfflineStartShowsUsefulEmptyStatesAndRoutesToSavedConnections()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        Assert.False(vm.Online);
        Assert.True(vm.Offline);
        Assert.False(vm.CanOperate);
        Assert.True(vm.NoTunnels);
        Assert.True(vm.NoConnections);
        Assert.True(vm.NoServers);
        Assert.False(vm.HasSelection);
        Assert.False(vm.CanDisconnect);
        Assert.False(vm.CanBeginLogin);
        await vm.ConnectAsync(null);
        Assert.True(vm.ConnectionsPage);
        vm.Navigate("unexpected");
        Assert.True(vm.ConnectionsPage);
        vm.ShowLogin(new ServerInfo { Name = "work" });
        await vm.BeginLoginAsync();
        Assert.Contains("Daemon", vm.LoginStatus);
        Assert.False(vm.LoginRunning);
    }

    [AvaloniaFact]
    public async Task StartConnectsToTheEndpointTheRuleNamesAndShowsItsConfigHome()
    {
        await using var workspace = new TestWorkspace(() => new DaemonEndpoint(@"\\.\pipe\qalum-daemon-70a1240c", @"C:\Users\me\.qalum"));
        workspace.Api.NegotiateError = new HttpRequestException("no daemon");
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.Equal(@"\\.\pipe\qalum-daemon-70a1240c", Assert.Single(workspace.Endpoints));
        // Before the daemon answers, the derived directory is shown; once it answers, its own.
        Assert.Equal(@"C:\Users\me\.qalum", vm.ConfigHome);
    }

    [AvaloniaFact]
    public async Task UnreachableDaemonIsAStateWithInstructionsRetriedAndStartedOnlyThroughItsBootEntry()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("connection refused", new IOException("no such pipe"));
        var vm = workspace.ViewModel;
        vm.RetryDelay = TimeSpan.FromMilliseconds(10);
        await vm.StartAsync();
        Assert.False(vm.Online);
        Assert.False(vm.HasError);
        Assert.False(vm.Busy);
        Assert.Equal(MainViewModel.DaemonOfflineState, vm.DaemonState);
        Assert.Contains("重新開機", vm.DaemonHelp);
        Assert.Contains("qalum daemon start", vm.DaemonHelp);
        await UntilAsync(() => workspace.Api.NegotiateCount >= 3);
        Assert.Equal(MainViewModel.DaemonOfflineState, vm.DaemonState);
        // Started outside Desktop (by the OS at boot, or in a terminal): the next attempt attaches.
        workspace.Api.NegotiateError = null;
        await UntilAsync(() => vm.Online);
        Assert.Equal("Daemon 運行中", vm.DaemonState);
        Assert.False(vm.HasDaemonHelp);
        Assert.Equal(0, workspace.Api.ShutdownCount);
        // DT-070: one request to the operating system (no boot entry here), never a process of the CLI.
        Assert.Single(workspace.Platform.DaemonStarts);
    }

    [AvaloniaTheory]
    [InlineData(DaemonVersionProblem.DaemonTooOld, "Daemon 版本過舊")]
    [InlineData(DaemonVersionProblem.DesktopTooOld, "Qalum Desktop 版本過舊")]
    public async Task IncompatibleDaemonSaysWhichSideToUpdate(DaemonVersionProblem problem, string state)
    {
        await using var workspace = new TestWorkspace();
        var (lowest, highest) = problem == DaemonVersionProblem.DaemonTooOld ? (new Version(1, 0), new Version(1, 0)) : (new Version(2, 0), new Version(2, 0));
        workspace.Api.NegotiateError = new DaemonVersionException(problem, "API 1.1 is needed for test", lowest, highest, new Version(1, 1));
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.False(vm.Online);
        Assert.Equal(state, vm.DaemonState);
        Assert.Contains("1.1", vm.Error);
        Assert.Contains("1.1", vm.DaemonHelp);
    }

    [AvaloniaFact]
    public async Task EndpointTheEnvironmentCannotNameIsShownAndNothingIsDialled()
    {
        await using var workspace = new TestWorkspace(() => throw new DaemonEndpointException(DaemonEndpointProblem.NoUserHome, "no user home directory ($HOME); set QALUM_CONFIG_HOME", "$HOME"));
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.Equal("找不到使用者目錄（$HOME）；請設定 QALUM_CONFIG_HOME。", vm.Error);
        Assert.Empty(workspace.Endpoints);
        Assert.False(vm.Online);
    }

    [AvaloniaFact]
    public async Task AppearanceChangesPersistAndRaiseAnAppearanceEvent()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        var changed = 0;
        vm.AppearanceChanged += () => changed++;
        vm.DaylightIndex = 4;
        vm.Motion = false;
        vm.NotificationsEnabled = false;
        vm.CloseToTray = false;
        Assert.Equal("night", vm.Daylight);
        Assert.Equal("night", vm.ResolvedPhase);
        Assert.False(vm.Motion);
        Assert.Equal(2, changed);
        var saved = workspace.Store.Load();
        Assert.Equal("night", saved.Daylight);
        Assert.False(saved.Motion);
        Assert.False(saved.NotificationsEnabled);
        Assert.False(saved.CloseToTray);
        vm.DaylightIndex = 50;
        Assert.Equal("night", vm.Daylight);
    }

    [AvaloniaFact]
    public async Task FailedAutoStartUpdatePreservesActualPlatformState()
    {
        await using var workspace = new TestWorkspace();
        workspace.Platform.AutoStartError = new UnauthorizedAccessException("denied for test");
        workspace.ViewModel.AutoStart = true;
        Assert.False(workspace.ViewModel.AutoStart);
        Assert.False(workspace.Platform.AutoStart);
        Assert.True(workspace.ViewModel.HasError);
        Assert.Contains("denied for test", workspace.ViewModel.Error);
        workspace.ViewModel.DismissErrorCommand.Execute(null);
        Assert.False(workspace.ViewModel.HasError);
    }

    [AvaloniaFact]
    public async Task FilteringSearchesNameServerAndAddressAndRefreshKeepsSelectedTunnel()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels =
        [
            new() { Name = "api", Server = "work", Public = "https://api.example.com", State = "connected", Requests = 8 },
            new() { Name = "web", Server = "staging", Public = "https://shop.example.com", State = "reconnecting", Requests = 5 }
        ];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.True(vm.Online);
        Assert.Equal(2, vm.VisibleTunnels.Count);
        vm.SelectedTunnel = vm.VisibleTunnels.Single(t => t.Name == "web");
        var logSubscriptions = workspace.Api.LogSubscriptions.Count;
        workspace.Api.Tunnels[1] = workspace.Api.Tunnels[1] with { State = "connected", Requests = 15 };
        await vm.RefreshAsync();
        Assert.Equal("web", vm.SelectedTunnel!.Name);
        Assert.Equal("connected", vm.SelectedTunnel.State);
        Assert.Equal(15, vm.SelectedTunnel.Info.Requests);
        Assert.Equal(logSubscriptions, workspace.Api.LogSubscriptions.Count);
        vm.Search = "STAGING";
        Assert.Equal("web", Assert.Single(vm.VisibleTunnels).Name);
        vm.Search = "SHOP.EXAMPLE";
        Assert.Equal("web", Assert.Single(vm.VisibleTunnels).Name);
        vm.Search = "api";
        Assert.Equal("api", Assert.Single(vm.VisibleTunnels).Name);
        vm.Search = "absent";
        Assert.True(vm.NoTunnels);
        Assert.False(vm.HasSelection);
        Assert.Equal("找不到符合的通道", vm.EmptyTitle);
        vm.Search = "";
        Assert.Equal(2, vm.VisibleTunnels.Count);
    }

    [AvaloniaFact]
    public async Task SavedConnectionUsesSelectedServerAndDisconnectReflectsDaemonState()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections = [new Connection { Name = "web", ServicePort = 3000 }];
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "approved" }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.Equal("work", vm.SelectedServer!.Name);
        await vm.ConnectAsync(vm.SelectedConnection);
        Assert.Equal(("web", "work"), Assert.Single(workspace.Api.Connects));
        Assert.True(vm.TunnelsPage);
        Assert.Equal("web", vm.SelectedTunnel!.Name);
        Assert.True(vm.CanDisconnect);
        await vm.DisconnectAsync(vm.SelectedTunnel);
        Assert.Equal("web", Assert.Single(workspace.Api.Disconnects));
        Assert.Equal("stopped", vm.SelectedTunnel!.State);
        Assert.False(vm.CanDisconnect);
    }

    [AvaloniaFact]
    public async Task LoginSupportsApprovalQrQuestionsAnswersAndSafeCancellation()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ShowLogin(new ServerInfo { Name = "work", Host = "https://work.example.com" });
        var login = vm.BeginLoginAsync();
        await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        await workspace.Api.LoginMessages.Writer.WriteAsync(new LoginEvent { Type = "started", Id = "login_123" });
        await workspace.Api.LoginMessages.Writer.WriteAsync(new LoginEvent { Type = "approve", Url = "https://work.example.com/approve", Fingerprint = "SHA256:test", ExpiresInSeconds = 60 });
        await UntilAsync(() => vm.HasApproval);
        Assert.NotNull(vm.LoginQr);
        Assert.Equal("SHA256:test", vm.Fingerprint);
        Assert.Equal(("work", (string?)null), (workspace.Api.LoginRequest!.Server, workspace.Api.LoginRequest.Name));
        await workspace.Api.LoginMessages.Writer.WriteAsync(new LoginEvent { Type = "question", Question = "code" });
        await UntilAsync(() => vm.LoginQuestion);
        vm.LoginAnswer = "ABCD-EFGH";
        await vm.AnswerLoginAsync();
        Assert.Equal(("login_123", "ABCD-EFGH"), Assert.Single(workspace.Api.Answers));
        Assert.False(vm.LoginQuestion);
        Assert.Equal("", vm.LoginAnswer);
        await vm.CancelLoginAsync();
        await login.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.Equal("login_123", Assert.Single(workspace.Api.CancelledLogins));
        Assert.False(vm.LoginRunning);
        Assert.False(vm.LoginOpen);
        Assert.True(workspace.Api.LoginCancelled.Task.IsCompleted);
        Assert.Equal(0, workspace.Api.ShutdownCount);
    }

    [AvaloniaFact]
    public async Task LoginDoneAndBrowserLinksUseDaemonResults()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ShowLogin(new ServerInfo { Name = "work" });
        workspace.Api.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "started", Id = "login_123" });
        workspace.Api.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "done", Server = "work" });
        workspace.Api.LoginMessages.Writer.Complete();
        await vm.BeginLoginAsync();
        Assert.Contains("登入成功", vm.LoginStatus);
        Assert.False(vm.LoginRunning);
        Assert.True(vm.HasNotice);
        await vm.OpenInspectorAsync();
        Assert.Equal("http://127.0.0.1:4653/login?c=test-once", Assert.Single(workspace.Platform.BrowserUrls));
        await vm.OpenConsoleAsync(new ServerInfo { Name = "work", Host = "https://work.example.com" });
        Assert.Equal("https://work.example.com/console/", workspace.Platform.BrowserUrls[1]);
        await vm.DisposeAsync();
        Assert.Equal(0, workspace.Api.ShutdownCount);
        Assert.True(workspace.Api.Disposed);
    }

    [AvaloniaFact]
    public async Task CancellingBeforeDaemonGivesLoginIdStillClosesTheStream()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ShowLogin(new ServerInfo { Name = "work" });
        var login = vm.BeginLoginAsync();
        await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        await vm.CancelLoginAsync();
        await login.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.Empty(workspace.Api.CancelledLogins);
        Assert.True(workspace.Api.LoginCancelled.Task.IsCompleted);
        Assert.False(vm.LoginRunning);
        Assert.False(vm.LoginOpen);
        Assert.Empty(workspace.Platform.BrowserUrls);
        Assert.Equal(0, workspace.Api.ShutdownCount);
    }

    [AvaloniaFact]
    public async Task LoginRefusalIsShownAndDoesNotClaimSuccess()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ShowLogin(new ServerInfo { Name = "work" });
        workspace.Api.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "started", Id = "login_123" });
        workspace.Api.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "error", Error = "approval rejected", ErrorCode = "rejected" });
        workspace.Api.LoginMessages.Writer.Complete();
        await vm.BeginLoginAsync();
        Assert.Contains("approval rejected", vm.LoginStatus);
        Assert.False(vm.HasNotice);
        Assert.False(vm.LoginRunning);
        Assert.False(vm.LoginQuestion);
    }

    [AvaloniaFact]
    public async Task StoppingDaemonRequiresExplicitConfirmation()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.StopDaemonAsync();
        Assert.True(vm.Online);
        Assert.Equal(0, workspace.Api.ShutdownCount);
        string? question = null;
        vm.ConfirmAsync = message => { question = message; return Task.FromResult(true); };
        await vm.StopDaemonAsync();
        Assert.False(vm.Online);
        Assert.Equal(1, workspace.Api.ShutdownCount);
        Assert.True(workspace.Api.Disposed);
        // The confirmation says Desktop will not start it again, and how the user can.
        Assert.Contains("qalum daemon start", question);
        Assert.Equal("Daemon 已停止", vm.DaemonState);
        Assert.Contains("qalum daemon start", vm.DaemonHelp);
    }

    private static async Task UntilAsync(Func<bool> done)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, deadline.Token);
    }

    [Theory]
    [InlineData("connecting", true)]
    [InlineData("connected", true)]
    [InlineData("reconnecting", true)]
    [InlineData("failed", false)]
    [InlineData("stopped", false)]
    public void TunnelActionsMatchLifecycleState(string state, bool canDisconnect)
    {
        var row = new TunnelRow(new TunnelInfo { Name = "web", State = state });
        Assert.Equal(canDisconnect, row.CanDisconnect);
    }

    [Fact]
    public void RequestedAndAllocatedNamesAndRetryDetailsRemainDistinct()
    {
        var row = new TunnelRow(new TunnelInfo
        {
            Name = "web", Requested = "shop", Allocated = "shop-7a", State = "reconnecting",
            Attempt = 3, NextInMs = 4500, Reason = "server unavailable", Local = 3000,
            LocalHost = "127.0.0.1", Origin = "remote", Waiting = true
        });
        Assert.Equal("shop", row.Requested);
        Assert.Equal("shop-7a", row.Allocated);
        Assert.Contains("4.5", row.Reason);
        Assert.Contains("3", row.Reason);
        Assert.Contains("server unavailable", row.Reason);
        Assert.Equal("等待本機服務", row.Local);
        Assert.Equal("遠端開啟", row.Origin);
        var failed = new TunnelRow(row.Info with { State = "failed", Reason = "revoked" });
        Assert.Equal("revoked", failed.Reason);
        Assert.DoesNotContain("4.5", failed.Reason);
    }

    [Theory]
    [InlineData("no_credential")]
    [InlineData("not_logged_in")]
    public void CredentialErrorsGuideTheUserToLogin(string code)
    {
        var message = MainViewModel.UserError(new DaemonApiException(System.Net.HttpStatusCode.UnprocessableEntity,
            new ApiError { Error = "no key", ErrorCode = code, ExitCode = 3 }));
        Assert.Contains("登入", message);
        Assert.Contains("伺服器", message);
    }
}
