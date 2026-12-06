using Avalonia;
using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class WindowTests
{
    [AvaloniaFact]
    public async Task SearchInputFiltersDaemonRowsAndNavigationKeepsTheSameWorkspace()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels =
        [
            new TunnelInfo { Name = "web", Server = "work", State = "connected", Public = "https://web.example.com", Local = 3000 },
            new TunnelInfo { Name = "api", Server = "work", State = "connected", Public = "https://api.example.com", Local = 8080 }
        ];
        await workspace.ViewModel.AttachAsync("fake-endpoint");
        var window = new MainWindow(workspace.ViewModel);
        try
        {
            window.Show();
            Dispatcher.UIThread.RunJobs();
            var search = window.FindControl<TextBox>("TunnelSearch")!;
            Assert.NotNull(search);
            search.Focus();
            window.KeyTextInput("API");
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("API", workspace.ViewModel.Search);
            Assert.Equal("api", Assert.Single(workspace.ViewModel.VisibleTunnels).Name);
            var list = window.FindControl<ListBox>("TunnelList")!;
            Assert.Equal("api", ((ViewModels.TunnelRow)list.SelectedItem!).Name);
            var connections = window.GetVisualDescendants().OfType<Button>()
                .Single(b => AutomationProperties.GetName(b) == "已存連線");
            connections.Command!.Execute(connections.CommandParameter);
            Dispatcher.UIThread.RunJobs();
            Assert.True(workspace.ViewModel.ConnectionsPage);
            Assert.True(workspace.ViewModel.NoConnections);
            Assert.Equal("API", workspace.ViewModel.Search);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task CoreTunnelControlsRemainWithinMinimumWindowBounds()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels = [new TunnelInfo { Name = "web", Server = "work", State = "connected", Public = "https://web.example.com", Local = 3000 }];
        await workspace.ViewModel.AttachAsync("fake-endpoint");
        var window = new MainWindow(workspace.ViewModel) { Width = 980, Height = 740 };
        try
        {
            window.Show();
            Dispatcher.UIThread.RunJobs();
            foreach (var name in new[] { "TunnelSearch", "TunnelList", "LogsScroll", "AppearanceButton" })
            {
                var control = window.FindControl<Control>(name)!;
                Assert.NotNull(control);
                Assert.True(control.IsVisible);
                Assert.True(control.Bounds.Width > 0 && control.Bounds.Height > 0, name + " has no usable layout");
                var position = control.TranslatePoint(new Point(), window)!.Value;
                Assert.True(position.X >= 0 && position.Y >= 0, name + " starts outside the window");
                Assert.True(position.X + control.Bounds.Width <= window.Bounds.Width + 1, name + " overflows horizontally");
                Assert.True(position.Y + control.Bounds.Height <= window.Bounds.Height + 1, name + " overflows vertically");
            }
            Assert.True(window.FindControl<ListBox>("TunnelList")!.Bounds.Height >= 60);
            workspace.ViewModel.Navigate("settings");
            Dispatcher.UIThread.RunJobs();
            Assert.True(workspace.ViewModel.SettingsPage);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task BoundListRefreshPreservesSelectionWithoutRestartingLogFollow()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels =
        [
            new TunnelInfo { Name = "api", Server = "work", State = "connected", Local = 8080 },
            new TunnelInfo { Name = "web", Server = "work", State = "connected", Local = 3000 }
        ];
        await workspace.ViewModel.AttachAsync("fake-endpoint");
        var window = new MainWindow(workspace.ViewModel);
        try
        {
            window.Show();
            Dispatcher.UIThread.RunJobs();
            var list = window.FindControl<ListBox>("TunnelList")!;
            list.SelectedIndex = 1;
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("web", workspace.ViewModel.SelectedTunnel!.Name);
            var subscriptions = workspace.Api.LogSubscriptions.Count;
            workspace.Api.Tunnels[1] = workspace.Api.Tunnels[1] with { Requests = 37 };
            await workspace.ViewModel.RefreshAsync();
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("web", workspace.ViewModel.SelectedTunnel!.Name);
            Assert.Equal("web", ((ViewModels.TunnelRow)list.SelectedItem!).Name);
            Assert.Equal(37, workspace.ViewModel.SelectedTunnel.Info.Requests);
            Assert.Equal(subscriptions, workspace.Api.LogSubscriptions.Count);
        }
        finally { window.Close(); }
    }
}
