using Avalonia.Controls;
using Avalonia.Controls.Documents;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// V11: without a daemon nothing can be read, which must never look like an empty configuration. Every page
/// shares one prominent block saying the daemon is not running, what to do and that Desktop retries; empty
/// pages say they cannot read; the header summary says 離線. "還沒有…" appears only when the daemon answered
/// and the list really is empty.
/// </summary>
public sealed class OfflineStateTests
{
    private static readonly string[] Pages = ["tunnels", "connections", "remote", "servers", "settings"];
    // The texts that say "nothing is saved".
    private static readonly string[] NothingSaved = ["還沒有", "尚無", "準備好連接你的第一個服務"];

    [AvaloniaFact]
    public async Task OfflineEveryPageShowsTheBlockAndNoPageSaysNothingIsSaved()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("no daemon", new IOException("no such pipe"));
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            foreach (var page in Pages)
            {
                vm.Navigate(page);
                Dispatcher.UIThread.RunJobs();
                var texts = VisibleTexts(window);
                foreach (var phrase in NothingSaved)
                    Assert.DoesNotContain(texts, t => t.Contains(phrase));
                var block = window.FindControl<Border>("DaemonOfflineBlock")!;
                Assert.True(block.IsEffectivelyVisible, page);
                Assert.Equal("Daemon 沒有在執行", window.FindControl<TextBlock>("DaemonOfflineTitle")!.Text);
                var blockTexts = block.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible).Select(t => t.Text ?? "").ToList();
                Assert.Contains(MainViewModel.OfflineExplanation, blockTexts);
                Assert.Contains(blockTexts, t => t.Contains("qalum daemon start") && t.Contains("重新開機"));
                Assert.Contains("每 3 秒自動重試。", blockTexts);
                Assert.Contains("離線", texts);
                Assert.DoesNotContain(texts, t => t.Contains("個已連線"));
                if (page != "settings") Assert.Contains("無法讀取：daemon 沒有在執行", texts);
            }
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task OnlyAnAnsweringDaemonWithNothingSavedSaysSo()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            vm.Navigate("connections");
            Dispatcher.UIThread.RunJobs();
            Assert.Contains("還沒有已存連線", VisibleTexts(window));
            vm.Navigate("servers");
            Dispatcher.UIThread.RunJobs();
            Assert.Contains("還沒有已存伺服器", VisibleTexts(window));
            vm.Navigate("tunnels");
            Dispatcher.UIThread.RunJobs();
            var texts = VisibleTexts(window);
            Assert.Contains("準備好連接你的第一個服務了嗎？", texts);
            Assert.Contains(texts, t => t.Contains("0 個已連線"));
            Assert.DoesNotContain("離線", texts);
            Assert.DoesNotContain(texts, t => t.StartsWith("無法讀取"));
            Assert.False(window.FindControl<Border>("DaemonOfflineBlock")!.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task TheBlockGoesAwayOnceTheDaemonAnswers()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("no daemon");
        var vm = workspace.ViewModel;
        vm.RetryDelay = TimeSpan.FromMilliseconds(10);
        await vm.StartAsync();
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            vm.Navigate("connections");
            Dispatcher.UIThread.RunJobs();
            var block = window.FindControl<Border>("DaemonOfflineBlock")!;
            Assert.True(block.IsEffectivelyVisible);
            workspace.Api.NegotiateError = null;
            await UntilAsync(() => vm.Online);
            Dispatcher.UIThread.RunJobs();
            Assert.False(block.IsEffectivelyVisible);
            Assert.Contains("還沒有已存連線", VisibleTexts(window));
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ADaemonThatStopsLeavesNoNothingSavedTextOnTheRemoteDetails()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true }];
        workspace.Api.RemoteStatuses = [new RemoteStatus { Server = "work", Paired = true, Enabled = true, State = "connected" }];
        var vm = workspace.ViewModel;
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            vm.Navigate("remote");
            await UntilAsync(() => vm.SelectedRemote is not null);
            Dispatcher.UIThread.RunJobs();
            Assert.Contains("此伺服器尚無使用者層級已存連線。", VisibleTexts(window));
            // Stopped from Desktop (and not started again): the details stay, but say they cannot be read.
            workspace.Api.NegotiateError = new HttpRequestException("no daemon");
            await vm.StopDaemonAsync();
            Dispatcher.UIThread.RunJobs();
            var texts = VisibleTexts(window);
            foreach (var phrase in NothingSaved) Assert.DoesNotContain(texts, t => t.Contains(phrase));
            Assert.Contains("無法讀取：daemon 沒有在執行", texts);
            Assert.True(window.FindControl<Border>("DaemonOfflineBlock")!.IsEffectivelyVisible);
            Assert.Equal("離線", vm.Summary);
        }
        finally { window.Close(); }
    }

    private static List<string> VisibleTexts(Window window) =>
        window.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible)
            .Select(t => t.Text is { Length: > 0 } text ? text : string.Concat(t.Inlines?.OfType<Run>().Select(r => r.Text) ?? []))
            .ToList();

    private static async Task UntilAsync(Func<bool> done)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, deadline.Token);
    }
}
