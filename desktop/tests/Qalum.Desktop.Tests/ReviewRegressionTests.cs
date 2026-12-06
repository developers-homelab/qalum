using System.Runtime.CompilerServices;
using Avalonia;
using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.Media;
using Avalonia.Styling;
using Qalum.Api;
using Qalum.Desktop.Controls;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class ReviewRegressionTests
{
    [AvaloniaFact]
    public async Task NextLoginQuestionSurvivesPreviousAnswerPostCompletingLater()
    {
        await using var workspace = new ReviewWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var login = await StartQuestionAsync(workspace);
        var answerStarted = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var answerResponse = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        workspace.Api.Answer = (_, _, ct) => { answerStarted.TrySetResult(); return answerResponse.Task.WaitAsync(ct); };
        vm.LoginAnswer = "ABCD-EFGH";
        var posting = vm.RunOperationAsync(vm.AnswerLoginAsync);
        try
        {
            await answerStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
            workspace.Api.Inner.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "question", Question = "name", Default = "new-work" });
            await UntilAsync(() => vm.LoginQuestion && vm.LoginPrompt.Contains("名稱"));
            answerResponse.TrySetResult();
            await posting.WaitAsync(TimeSpan.FromSeconds(5));
            Assert.True(vm.LoginQuestion);
            Assert.Equal("new-work", vm.LoginAnswer);
            Assert.Contains("名稱", vm.LoginPrompt);
        }
        finally
        {
            answerResponse.TrySetResult();
            await posting;
            await vm.CancelLoginAsync();
            await login.WaitAsync(TimeSpan.FromSeconds(5));
        }
    }

    [AvaloniaFact]
    public async Task CancelLoginCommandStillCancelsStreamWhileAnotherOperationIsBusy()
    {
        await using var workspace = new ReviewWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var login = await StartQuestionAsync(workspace);
        var releaseOperation = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var busyOperation = vm.RunOperationAsync(() => releaseOperation.Task);
        try
        {
            Assert.True(vm.Busy);
            vm.CancelLoginCommand.Execute(null);
            await workspace.Api.Inner.LoginCancelled.Task.WaitAsync(TimeSpan.FromSeconds(5));
            await login.WaitAsync(TimeSpan.FromSeconds(5));
            Assert.False(vm.LoginOpen);
            Assert.False(vm.LoginRunning);
            Assert.True(vm.Busy);
            Assert.Equal(0, workspace.Api.Inner.ShutdownCount);
        }
        finally { releaseOperation.TrySetResult(); await busyOperation; }
    }

    [AvaloniaFact]
    public async Task ChangingSelectedTunnelWhileLogsArePausedNeverMislabelsOldLogs()
    {
        await using var workspace = new ReviewWorkspace();
        workspace.Api.Inner.Tunnels =
        [new() { Name = "api", State = "connected" }, new() { Name = "web", State = "connected" }];
        workspace.Api.Logs = NameMarkedLogs;
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await UntilAsync(() => vm.Logs.Contains("api-only-marker"));
        vm.FollowLogs = false;
        vm.SelectedTunnel = vm.VisibleTunnels.Single(t => t.Name == "web");
        Assert.Equal("web", vm.SelectedTunnel!.Name);
        Assert.DoesNotContain("api-only-marker", vm.Logs);
    }

    [AvaloniaFact]
    public async Task BusyTransitionsNotifyTrayObserversWhenActionsBecomeAvailableAgain()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var observed = new List<(bool Busy, bool Operable)>();
        vm.StateChanged += () => observed.Add((vm.Busy, vm.CanOperate));
        var release = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var operation = vm.RunOperationAsync(() => release.Task);
        try
        {
            Assert.Contains((true, false), observed);
            release.TrySetResult();
            await operation;
            Assert.Contains((false, true), observed);
        }
        finally { release.TrySetResult(); await operation; }
    }

    [AvaloniaFact]
    public async Task SearchingTheWindowNeverRemovesOtherTunnelActionsFromTraySource()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels =
        [new() { Name = "api", State = "connected" }, new() { Name = "web", State = "reconnecting" }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Search = "api";
        Assert.Single(vm.VisibleTunnels);
        Assert.Equal(new[] { "api", "web" }, vm.AllTunnels.Where(t => t.CanDisconnect).Select(t => t.Name));
        vm.Search = "absent";
        Assert.Empty(vm.VisibleTunnels);
        Assert.Equal(2, vm.AllTunnels.Count(t => t.CanDisconnect));
    }

    [AvaloniaTheory]
    [InlineData("dawn", "#eef3f8", "#245d82", false)]
    [InlineData("day", "#e9f4fc", "#166284", false)]
    [InlineData("dusk", "#232033", "#f2be96", true)]
    [InlineData("night", "#13233b", "#8eb7d6", true)]
    public void NativePaletteMatchesConsoleAndUsesCorrectControlContrast(string phase, string ground, string accent, bool dark)
    {
        var app = Application.Current!;
        try
        {
            AppearanceService.Apply(app, phase);
            Assert.Equal(Color.Parse(ground), Assert.IsType<SolidColorBrush>(app.Resources["Ground"]).Color);
            Assert.Equal(Color.Parse(accent), Assert.IsType<SolidColorBrush>(app.Resources["Accent"]).Color);
            Assert.Equal(dark ? ThemeVariant.Dark : ThemeVariant.Light, app.RequestedThemeVariant);
            foreach (var resource in new[] { "Surface", "Raised", "Sunken", "Hover", "Nav", "Selected", "Line", "Text", "Muted", "Loud", "OnAccent", "Ok", "Danger", "Brass", "HeroBackground" })
                Assert.IsType<SolidColorBrush>(app.Resources[resource]);
        }
        finally { AppearanceService.Apply(app, "day"); }
    }

    [AvaloniaFact]
    public void MinimizedNativeWindowStopsSceneWorkAndRestoringResumesIt()
    {
        var scene = new BurrowScene { Width = 220, Height = 148 };
        var window = new Window { Width = 250, Height = 250, Content = scene };
        try
        {
            window.Show();
            Assert.True(scene.IsAnimationRunning);
            window.WindowState = WindowState.Minimized;
            Assert.False(scene.IsAnimationRunning);
            window.WindowState = WindowState.Normal;
            Assert.True(scene.IsAnimationRunning);
            window.Hide();
            Assert.False(scene.IsAnimationRunning);
            window.Show();
            Assert.True(scene.IsAnimationRunning);
        }
        finally { window.Close(); }
        Assert.False(scene.IsAnimationRunning);
    }

    private static async Task<Task> StartQuestionAsync(ReviewWorkspace workspace)
    {
        var vm = workspace.ViewModel;
        vm.ShowLogin(new ServerInfo { Name = "work" });
        var login = vm.BeginLoginAsync();
        await workspace.Api.Inner.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        workspace.Api.Inner.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "started", Id = "login_review" });
        workspace.Api.Inner.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "question", Question = "code" });
        await UntilAsync(() => vm.LoginQuestion);
        return login;
    }

    private static async IAsyncEnumerable<LogLine> NameMarkedLogs(string name, [EnumeratorCancellation] CancellationToken ct)
    {
        yield return new LogLine { Name = name, Ts = DateTimeOffset.UtcNow, Text = name + "-only-marker" };
        await Task.Delay(Timeout.Infinite, ct);
    }

    private static async Task UntilAsync(Func<bool> ready)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!ready()) await Task.Delay(10, timeout.Token);
    }

    private sealed class ReviewWorkspace : IAsyncDisposable
    {
        private readonly string directory = Path.Combine(Path.GetTempPath(), "qalum-review-tests-" + Guid.NewGuid().ToString("N"));
        public ReviewDaemon Api { get; } = new();
        public MainViewModel ViewModel { get; }
        public ReviewWorkspace() => ViewModel = new MainViewModel(new TestPlatform(), new SettingsStore(directory), clientFactory: _ => Api, locateCli: () => null);
        public async ValueTask DisposeAsync()
        {
            await ViewModel.DisposeAsync();
            if (Directory.Exists(directory)) Directory.Delete(directory, recursive: true);
        }
    }

    private sealed class ReviewDaemon : IDaemonClient
    {
        public TestDaemon Inner { get; } = new();
        public Func<string, string, CancellationToken, Task>? Answer { get; set; }
        public Func<string, CancellationToken, IAsyncEnumerable<LogLine>>? Logs { get; set; }
        public Task NegotiateAsync(CancellationToken ct = default) => Inner.NegotiateAsync(ct);
        public Task<Status> GetInfoAsync(CancellationToken ct = default) => Inner.GetInfoAsync(ct);
        public Task<VersionInfo> GetVersionAsync(CancellationToken ct = default) => Inner.GetVersionAsync(ct);
        public Task<IReadOnlyList<TunnelInfo>> GetTunnelsAsync(CancellationToken ct = default) => Inner.GetTunnelsAsync(ct);
        public Task<IReadOnlyList<Connection>> GetConnectionsAsync(ConfigTarget? target = null, CancellationToken ct = default) => Inner.GetConnectionsAsync(target, ct);
        public Task<IReadOnlyList<ServerInfo>> GetServersAsync(ConfigTarget? target = null, CancellationToken ct = default) => Inner.GetServersAsync(target, ct);
        public Task<TunnelInfo> ConnectAsync(string name, string? server = null, ConfigTarget? target = null, int? pid = null, CancellationToken ct = default) => Inner.ConnectAsync(name, server, target, pid, ct);
        public Task<LocalConfigInfo> FindLocalConfigAsync(string dir, CancellationToken ct = default) => Inner.FindLocalConfigAsync(dir, ct);
        public Task<LocalConfigInfo> InitLocalConfigAsync(LocalConfigInitRequest request, CancellationToken ct = default) => Inner.InitLocalConfigAsync(request, ct);
        public Task<IReadOnlyList<StackInfo>> GetStacksAsync(CancellationToken ct = default) => Inner.GetStacksAsync(ct);
        public Task<StackInfo> AddStackAsync(StackRequest request, CancellationToken ct = default) => Inner.AddStackAsync(request, ct);
        public Task<StackInfo> UpStackAsync(string stack, StackUpRequest request, CancellationToken ct = default) => Inner.UpStackAsync(stack, request, ct);
        public Task<StackInfo> DownStackAsync(string stack, CancellationToken ct = default) => Inner.DownStackAsync(stack, ct);
        public Task<StackInfo> RemoveStackAsync(string stack, CancellationToken ct = default) => Inner.RemoveStackAsync(stack, ct);
        public Task<TunnelInfo> DisconnectAsync(string name, CancellationToken ct = default) => Inner.DisconnectAsync(name, ct);
        public Task<DaemonEventSubscription> SubscribeEventsAsync(CancellationToken ct = default) => Inner.SubscribeEventsAsync(ct);
        public IAsyncEnumerable<DaemonEvent> FollowEventsAsync(CancellationToken ct = default) => Inner.FollowEventsAsync(ct);
        public IAsyncEnumerable<LogLine> FollowLogsAsync(string name, CancellationToken ct = default) => Logs?.Invoke(name, ct) ?? Inner.FollowLogsAsync(name, ct);
        public IAsyncEnumerable<LoginEvent> LoginAsync(LoginRequest request, CancellationToken ct = default) => Inner.LoginAsync(request, ct);
        public Task AnswerLoginAsync(string id, string answer, CancellationToken ct = default) => Answer?.Invoke(id, answer, ct) ?? Inner.AnswerLoginAsync(id, answer, ct);
        public Task CancelLoginAsync(string id, CancellationToken ct = default) => Inner.CancelLoginAsync(id, ct);
        public Task<WebInfo> CreateInspectorSessionAsync(string lang, CancellationToken ct = default) => Inner.CreateInspectorSessionAsync(lang, ct);
        public Task ShutdownAsync(CancellationToken ct = default) => Inner.ShutdownAsync(ct);
        public Task<IReadOnlyList<RemoteStatus>> GetRemoteAsync(CancellationToken ct = default) => Inner.GetRemoteAsync(ct);
        public Task<RemoteStatus> SetRemoteAsync(string server, bool enabled, CancellationToken ct = default) => Inner.SetRemoteAsync(server, enabled, ct);
        public IAsyncEnumerable<RemotePairingEvent> PairRemoteAsync(string server, CancellationToken ct = default) => Inner.PairRemoteAsync(server, ct);
        public Task<IReadOnlyList<RemoteConnectionPermission>> GetRemoteConnectionsAsync(string server, CancellationToken ct = default) => Inner.GetRemoteConnectionsAsync(server, ct);
        public Task<RemoteConnectionPermission> SetRemoteConnectionAsync(string server, string name, bool allowed, CancellationToken ct = default) => Inner.SetRemoteConnectionAsync(server, name, allowed, ct);
        public Task<IReadOnlyList<CredentialInfo>> GetCredentialsAsync(CancellationToken ct = default) => Inner.GetCredentialsAsync(ct);
        public Task<CredentialLogoutResult> LogoutAsync(string server, CancellationToken ct = default) => Inner.LogoutAsync(server, ct);
        public Task<TunnelInfo[]> DisconnectAllAsync(CancellationToken ct = default) => Inner.DisconnectAllAsync(ct);
        public Task<ServerInfo> AddServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default) => Inner.AddServerAsync(name, host, target, ct);
        public Task<ServerInfo> UpdateServerAsync(string name, string host, ConfigTarget? target = null, CancellationToken ct = default) => Inner.UpdateServerAsync(name, host, target, ct);
        public Task RemoveServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) => Inner.RemoveServerAsync(name, target, ct);
        public Task<ServerInfo> UseServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) => Inner.UseServerAsync(name, target, ct);
        public Task<Connection> AddConnectionAsync(ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default) => Inner.AddConnectionAsync(request, target, ct);
        public Task<Connection> UpdateConnectionAsync(string name, ConnectionRequest request, ConfigTarget? target = null, CancellationToken ct = default) => Inner.UpdateConnectionAsync(name, request, target, ct);
        public Task<Connection> RenameConnectionAsync(string name, string newName, ConfigTarget? target = null, CancellationToken ct = default) => Inner.RenameConnectionAsync(name, newName, target, ct);
        public Task RemoveConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) => Inner.RemoveConnectionAsync(name, target, ct);
        public Task<ServerInfo> GetServerAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) => Inner.GetServerAsync(name, target, ct);
        public Task<Connection> GetConnectionAsync(string name, ConfigTarget? target = null, CancellationToken ct = default) => Inner.GetConnectionAsync(name, target, ct);
        public Task<IReadOnlyList<DiagnosticResult>> GetDiagnosticsAsync(CancellationToken ct = default) => Inner.GetDiagnosticsAsync(ct);
        public Task<RemoteStatus> SetRemoteManageConnectionsAsync(string server, bool enabled, bool manageConnections, CancellationToken ct = default) => Inner.SetRemoteManageConnectionsAsync(server, enabled, manageConnections, ct);
        public void Dispose() => Inner.Dispose();
    }
}
