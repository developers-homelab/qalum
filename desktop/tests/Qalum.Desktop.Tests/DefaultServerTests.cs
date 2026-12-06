using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// V6: the sidebar's console and the saved connections follow the default server (`config server use`),
/// wherever it was changed; a server's own "⋯" opens that server's console.
/// </summary>
public sealed class DefaultServerTests
{
    private const string ServersChanged = "{\"type\":\"config\",\"action\":\"changed\",\"resource\":\"servers\",\"time\":\"2026-11-28T10:00:00Z\"}";

    [AvaloniaFact]
    public async Task ADefaultChangedByTheCliMovesTheConsoleThePickerAndConnect()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections = [new Connection { Name = "web", ServicePort = 3000 }];
        workspace.Api.Servers =
        [
            new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "approved" },
            new ServerInfo { Name = "home", Host = "https://home.example.com", DeviceKey = "approved" },
            new ServerInfo { Name = "lab", Host = "https://lab.example.com", DeviceKey = "approved" }
        ];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.Equal("work", vm.DefaultServer!.Name);
        Assert.Equal("work", vm.SelectedServer!.Name);

        // A server picked by hand is what "連線" uses, and a refresh with the same default keeps it.
        vm.SelectedServer = vm.Servers.Single(s => s.Name == "lab");
        await vm.ConnectAsync(vm.SelectedConnection);
        Assert.Equal(("web", "lab"), workspace.Api.Connects[^1]);
        await vm.RefreshAsync();
        Assert.Equal("lab", vm.SelectedServer!.Name);
        // The hand-picked server is not the default: the sidebar and the tray still use "work".
        await RunAsync(vm, () => vm.ConsoleCommand.Execute(null));
        Assert.Equal("https://work.example.com/console/", workspace.Platform.BrowserUrls[^1]);
        await RunAsync(vm, () => vm.QuickConnectCommand.Execute(vm.Connections.Single()));
        Assert.Equal(("web", "work"), workspace.Api.Connects[^1]);

        // `qalum config server use home` in a terminal: the daemon says the servers changed.
        workspace.Api.Servers = workspace.Api.Servers.Select(s => s with { Current = s.Name == "home" }).ToList();
        workspace.Api.SendEvent(ServersChanged);
        await UntilAsync(() => vm.DefaultServer?.Name == "home");
        Assert.Equal("home", vm.SelectedServer!.Name);
        await vm.ConnectAsync(vm.SelectedConnection);
        Assert.Equal(("web", "home"), workspace.Api.Connects[^1]);
        await RunAsync(vm, () => vm.QuickConnectCommand.Execute(vm.Connections.Single()));
        Assert.Equal(("web", "home"), workspace.Api.Connects[^1]);
        await RunAsync(vm, () => vm.ConsoleCommand.Execute(null));
        Assert.Equal("https://home.example.com/console/", workspace.Platform.BrowserUrls[^1]);
    }

    [AvaloniaFact]
    public async Task SettingTheDefaultInDesktopMovesThePickerAndARemovedPickFallsBackToTheDefault()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers =
        [
            new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true },
            new ServerInfo { Name = "home", Host = "https://home.example.com" },
            new ServerInfo { Name = "lab", Host = "https://lab.example.com" }
        ];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.SelectedServer = vm.Servers.Single(s => s.Name == "lab");
        await vm.UseServerAsync(vm.Servers.Single(s => s.Name == "home"));
        Assert.Equal("home", vm.DefaultServer!.Name);
        Assert.Equal("home", vm.SelectedServer!.Name);

        vm.SelectedServer = vm.Servers.Single(s => s.Name == "lab");
        workspace.Api.Servers.RemoveAll(s => s.Name == "lab");
        workspace.Api.SendEvent(ServersChanged);
        await UntilAsync(() => vm.Servers.All(s => s.Name != "lab"));
        Assert.Equal("home", vm.SelectedServer!.Name);
    }

    [AvaloniaFact]
    public async Task NoDefaultServerSendsTheSidebarConsoleToTheServersPage()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com" }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await RunAsync(vm, () => vm.ConsoleCommand.Execute(null));
        Assert.Empty(workspace.Platform.BrowserUrls);
        Assert.True(vm.ServersPage);
    }

    [AvaloniaFact]
    public async Task TheWindowFollowsANewDefaultAndEachServerOpensItsOwnConsole()
    {
        await using var workspace = ServerPageTests.CreateWorkspace();
        workspace.Api.Connections = [new Connection { Name = "web", ServicePort = 3000 }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var console = window.GetVisualDescendants().OfType<Button>().Single(b => Equals(b.Content, "開啟 Console ↗"));
            await ClickAsync(vm, console);
            Assert.Equal("https://approved.example.com/console/", workspace.Platform.BrowserUrls[^1]);

            // The CLI makes pending-srv the default.
            workspace.Api.Servers = workspace.Api.Servers.Select(s => s with { Current = s.Name == "pending-srv" }).ToList();
            workspace.Api.SendEvent(ServersChanged);
            await UntilAsync(() => vm.DefaultServer?.Name == "pending-srv");
            Dispatcher.UIThread.RunJobs();
            await ClickAsync(vm, console);
            Assert.Equal("https://pending.example.com/console/", workspace.Platform.BrowserUrls[^1]);

            // The saved connections page shows the new default in its picker, and "連線" uses it.
            vm.Navigate("connections"); Dispatcher.UIThread.RunJobs();
            var picker = window.GetVisualDescendants().OfType<ComboBox>().Single(c => AutomationProperties.GetName(c) == "連線使用的伺服器");
            Assert.Equal("pending-srv", Assert.IsType<ServerInfo>(picker.SelectedItem).Name);
            var connect = window.GetVisualDescendants().OfType<Button>().Single(b => Equals(b.Content, "連線") && b.DataContext is Connection);
            await ClickAsync(vm, connect);
            Assert.Equal(("web", "pending-srv"), workspace.Api.Connects[^1]);

            // A server's "⋯" opens that server's console, not the default's.
            vm.Navigate("servers"); Dispatcher.UIThread.RunJobs();
            var open = ServerPageTests.OpenMenuItems(window, "none-srv").Single(i => Equals(i.Header, "開啟主控台"));
            await RunAsync(vm, () => open.Command!.Execute(open.CommandParameter));
            Assert.Equal("https://none.example.com/console/", workspace.Platform.BrowserUrls[^1]);
        }
        finally { window.Close(); }
    }

    /// <summary>What a click does: the button must be visible and enabled, then its bound command runs.</summary>
    private static async Task ClickAsync(MainViewModel vm, Button button)
    {
        Assert.True(button.IsEffectivelyVisible && button.IsEffectivelyEnabled);
        await RunAsync(vm, () => button.Command!.Execute(button.CommandParameter));
    }

    /// <summary>Runs a command (which starts an operation) and waits until the operation is over.</summary>
    private static async Task RunAsync(MainViewModel vm, Action start)
    {
        Assert.False(vm.Busy);
        start();
        await UntilAsync(() => !vm.Busy);
        Dispatcher.UIThread.RunJobs();
    }

    private static async Task UntilAsync(Func<bool> done)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, timeout.Token);
    }
}
