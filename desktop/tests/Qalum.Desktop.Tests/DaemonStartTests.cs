using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Qalum.Api;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// DT-070: when Desktop starts and no daemon answers, it asks the operating system once to run the daemon's boot
/// entry (the one the installer registers), never the CLI; the offline block says how that went and offers
/// "啟動 daemon" again. A daemon the user stopped from Desktop is not started again by Desktop on its own.
/// </summary>
public sealed class DaemonStartTests
{
    private static readonly string Scope = DaemonEndpoint.Scope("/fake/.qalum");

    private static TestWorkspace Offline()
    {
        var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("no daemon", new IOException("no such pipe"));
        workspace.ViewModel.RetryDelay = TimeSpan.FromMilliseconds(10);
        return workspace;
    }

    [AvaloniaFact]
    public async Task ADaemonThatIsNotRunningIsStartedThroughItsBootEntryAndPickedUp()
    {
        await using var workspace = Offline();
        workspace.Platform.DaemonStart = new(DaemonStartOutcome.Requested);
        workspace.Platform.OnDaemonStart = () => workspace.Api.NegotiateError = null;
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.Equal([Scope], workspace.Platform.DaemonStarts);
        await UntilAsync(() => vm.Online);
        Assert.False(vm.StartingDaemon);
        Assert.False(vm.HasDaemonHelp);
        Assert.Single(workspace.Platform.DaemonStarts);
    }

    [AvaloniaFact]
    public async Task WhileTheRequestedDaemonComesUpTheBlockSaysItIsStarting()
    {
        await using var workspace = Offline();
        workspace.Platform.DaemonStart = new(DaemonStartOutcome.Requested);
        var vm = workspace.ViewModel;
        vm.StartPatience = TimeSpan.FromHours(1);
        await vm.StartAsync();
        Assert.True(vm.StartingDaemon);
        Assert.False(vm.CanStartDaemon);
        Assert.Equal("正在啟動 daemon…", vm.OfflineTitle);
        Assert.Contains("已請作業系統執行 daemon 的開機項目", vm.DaemonHelp);
        await UntilAsync(() => workspace.Api.NegotiateCount >= 3);
        Assert.Equal("正在啟動 daemon…", vm.DaemonState);
        Assert.Single(workspace.Platform.DaemonStarts);
    }

    [AvaloniaFact]
    public async Task ARequestedStartThatNeverAnswersSaysSoAndOffersTheButtonAgain()
    {
        await using var workspace = Offline();
        workspace.Platform.DaemonStart = new(DaemonStartOutcome.Requested);
        var vm = workspace.ViewModel;
        vm.StartPatience = TimeSpan.Zero;
        await vm.StartAsync();
        await UntilAsync(() => !vm.StartingDaemon);
        Assert.Contains("daemon 一直沒有回應", vm.DaemonHelp);
        Assert.Contains("qalum daemon status", vm.DaemonHelp);
        Assert.True(vm.CanStartDaemon);
        Assert.Equal(MainViewModel.DaemonOfflineState, vm.OfflineTitle);
    }

    [AvaloniaTheory]
    [InlineData(DaemonStartOutcome.NotRegistered, "", "qalum daemon autostart enable")]
    [InlineData(DaemonStartOutcome.NotPermitted, "Access is denied.", "沒有權限執行 daemon 的開機項目（Access is denied.）")]
    [InlineData(DaemonStartOutcome.NeedsAdministrator, "sudo launchctl kickstart system/net.qalum.daemon.x", "請在終端機執行 sudo launchctl kickstart system/net.qalum.daemon.x")]
    [InlineData(DaemonStartOutcome.Failed, "The task is disabled.", "無法執行 daemon 的開機項目：The task is disabled.")]
    public async Task AStartThatCannotHappenSaysWhyAndWhatToDoAndIsTriedOnlyOnce(DaemonStartOutcome outcome, string detail, string help)
    {
        await using var workspace = Offline();
        workspace.Platform.DaemonStart = new(outcome, detail);
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.Contains(help, vm.DaemonHelp);
        Assert.Contains("qalum daemon start", vm.DaemonHelp);
        Assert.Equal(MainViewModel.DaemonOfflineState, vm.OfflineTitle);
        Assert.True(vm.CanStartDaemon);
        // The retries keep the explanation and do not ask again by themselves.
        await UntilAsync(() => workspace.Api.NegotiateCount >= 4);
        Assert.Contains(help, vm.DaemonHelp);
        Assert.Single(workspace.Platform.DaemonStarts);
        // The button asks again.
        workspace.Platform.DaemonStart = new(DaemonStartOutcome.Requested);
        workspace.Platform.OnDaemonStart = () => workspace.Api.NegotiateError = null;
        vm.StartDaemonCommand.Execute(null);
        await UntilAsync(() => vm.Online);
        Assert.Equal(2, workspace.Platform.DaemonStarts.Count);
    }

    [AvaloniaFact]
    public async Task ARunningDaemonIsNotStartedAndOneTheUserStoppedIsNotStartedAgainByDesktop()
    {
        await using var workspace = new TestWorkspace();
        workspace.Platform.DaemonStart = new(DaemonStartOutcome.Requested);
        var vm = workspace.ViewModel;
        vm.RetryDelay = TimeSpan.FromMilliseconds(10);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.StartAsync();
        Assert.True(vm.Online);
        Assert.Empty(workspace.Platform.DaemonStarts);
        workspace.Api.NegotiateError = new HttpRequestException("stopped");
        await vm.StopDaemonAsync();
        await UntilAsync(() => workspace.Api.NegotiateCount >= 4);
        Assert.Empty(workspace.Platform.DaemonStarts);
        Assert.True(vm.CanStartDaemon);
        Assert.Contains("啟動 daemon", vm.DaemonHelp);
    }

    [AvaloniaFact]
    public async Task WithoutAnEndpointThereIsNothingToStart()
    {
        await using var workspace = new TestWorkspace(() => throw new DaemonEndpointException(DaemonEndpointProblem.NoUserHome, "no home", "$HOME"));
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.Empty(workspace.Platform.DaemonStarts);
        Assert.False(vm.CanStartDaemon);
    }

    [AvaloniaFact]
    public async Task TheOfflineBlockOffersTheButtonOnlyWhenAStartCanBeAsked()
    {
        await using var workspace = Offline();
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            Dispatcher.UIThread.RunJobs();
            var button = window.FindControl<Button>("StartDaemonButton")!;
            Assert.True(button.IsEffectivelyVisible);
            Assert.Equal("啟動 daemon", button.Content);
            Assert.False(window.FindControl<ProgressBar>("DaemonStartingBar")!.IsEffectivelyVisible);
            workspace.Api.NegotiateError = null;
            await UntilAsync(() => vm.Online);
            Dispatcher.UIThread.RunJobs();
            Assert.False(button.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    private static async Task UntilAsync(Func<bool> done)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, deadline.Token);
    }
}
