using Avalonia.Controls;
using Avalonia.LogicalTree;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>Saved connections and servers are created, edited and deleted from Desktop, through the daemon.</summary>
public sealed class CrudViewModelTests
{
    [AvaloniaFact]
    public async Task ConnectionIsCreatedEditedAndDeletedThroughTheDaemon()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AttachAsync("fake-endpoint");

        vm.NewConnectionCommand.Execute(null);
        var editor = Assert.IsType<ConnectionEditorViewModel>(vm.ConnectionEditor);
        Assert.True(editor.IsNew);
        editor.Name = "web"; editor.App = "web"; editor.ServicePort = "3000"; editor.ProtocolIndex = 1; editor.RestartIndex = 1;
        editor.Inspect = true; editor.InspectMaxEntries = "5";
        await vm.SaveConnectionAsync();
        Assert.Null(vm.ConnectionEditor);
        Assert.Equal("add-connection web", workspace.Api.ConfigWrites.Single());
        var request = workspace.Api.LastConnectionRequest!;
        Assert.Equal(("web", 3000, "https", "always", true, 5), (request.Name, request.ServicePort, request.ServiceProtocol, request.Restart, request.Inspect, request.InspectMaxEntries));
        Assert.Equal("web", Assert.Single(vm.Connections).Name);

        // The list may leave out restart and the inspect limits; the editor is filled from GET /connections/{name}.
        workspace.Api.SavedConnections["web"] = workspace.Api.Connections[0];
        workspace.Api.Connections[0] = workspace.Api.Connections[0] with { Restart = null, InspectMaxEntries = null };
        await vm.RefreshAsync();
        await vm.EditConnectionAsync(vm.Connections[0]);
        Assert.Equal(1, workspace.Api.Calls["connection:web"]);
        editor = vm.ConnectionEditor!;
        Assert.False(editor.IsNew);
        Assert.Equal(("web", "3000", 1, 1, "5"), (editor.Name, editor.ServicePort, editor.ProtocolIndex, editor.RestartIndex, editor.InspectMaxEntries));
        editor.ServicePort = "4000";
        await vm.SaveConnectionAsync();
        Assert.Equal("update-connection web", workspace.Api.ConfigWrites[^1]);
        Assert.Equal(4000, vm.Connections.Single().ServicePort);

        await vm.DeleteConnectionAsync(vm.Connections[0]);
        Assert.Equal("remove-connection web", workspace.Api.ConfigWrites[^1]);
        Assert.Empty(vm.Connections);
    }

    [AvaloniaFact]
    public async Task ConnectionFormKeepsTheDaemonRefusalAndStaysOpen()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        vm.ConnectionEditor!.Name = "web"; vm.ConnectionEditor.ServicePort = "3000";
        await vm.SaveConnectionAsync();
        Assert.NotNull(vm.ConnectionEditor);
        Assert.Equal("已有同名的連線，請換一個名稱。", vm.ConnectionEditor.Status);

        vm.ConnectionEditor.ServicePort = "not-a-port";
        await vm.SaveConnectionAsync();
        Assert.Contains("數字", vm.ConnectionEditor!.Status);
        Assert.Empty(workspace.Api.ConfigWrites);
    }

    // --- V5: renaming a saved connection (`config connection rename --global`) ---

    [AvaloniaFact]
    public async Task AChangedNameIsRenamedFirstThenTheOtherSettingsAreReplacedUnderTheNewName()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000, Restart = "always" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var editor = vm.ConnectionEditor!;
        Assert.True(editor.NameEditable);
        editor.Name = " api "; editor.ServicePort = "4000";
        await vm.SaveConnectionAsync();
        Assert.Null(vm.ConnectionEditor);
        // The rename names the old and the new name; the replace then targets the new one.
        Assert.Equal(["rename-connection web api", "update-connection api"], workspace.Api.ConfigWrites);
        Assert.Equal((4000, "always"), (workspace.Api.LastConnectionRequest!.ServicePort, workspace.Api.LastConnectionRequest.Restart));
        var saved = Assert.Single(vm.Connections);
        Assert.Equal(("api", 4000), (saved.Name, saved.ServicePort));
        Assert.Equal("api", vm.SelectedConnection?.Name);
        Assert.Equal("已將連線 web 改名為 api 並更新設定。", vm.Notice);
    }

    [AvaloniaFact]
    public async Task AnUnchangedNameIsNeverRenamed()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        vm.ConnectionEditor!.Name = "web ";
        vm.ConnectionEditor.ServicePort = "4000";
        await vm.SaveConnectionAsync();
        Assert.Equal(["update-connection web"], workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task ARenameToATakenNameIsExplainedAndTheFormStaysOnTheOldName()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Connections.Add(new Connection { Name = "api", ServicePort = 5000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single(c => c.Name == "web"));
        var editor = vm.ConnectionEditor!;
        editor.Name = "api"; editor.ServicePort = "4000";
        await vm.SaveConnectionAsync();
        Assert.Same(editor, vm.ConnectionEditor);
        Assert.Equal("已有同名的連線，請換一個名稱。", editor.Status);
        // Nothing but the refused rename was sent: the other settings are not saved under either name.
        Assert.Equal(["rename-connection web api"], workspace.Api.ConfigWrites);
        Assert.Equal(("web", "編輯連線：web", "api"), (editor.OriginalName, editor.Title, editor.Name));
        Assert.Equal([("api", 5000), ("web", 3000)], vm.Connections.Select(c => (c.Name, c.ServicePort)).Order());
    }

    [AvaloniaFact]
    public async Task ARenameRefusedForARunningTunnelSaysToStopItFirst()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        // The tunnel starts (from the CLI) before the tunnel list here hears of it: the daemon is the one that refuses.
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "web", State = "connected" });
        vm.ConnectionEditor!.Name = "api";
        await vm.SaveConnectionAsync();
        Assert.NotNull(vm.ConnectionEditor);
        Assert.Equal("通道執行中，請先停止通道再改名。", vm.ConnectionEditor.Status);
        Assert.Equal(["rename-connection web api"], workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task ARenameThatSavedWhileTheReplaceFailedSaysSoAndTheFormEditsTheNewName()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.UpdateConnectionError = new DaemonApiException(System.Net.HttpStatusCode.BadRequest,
            new ApiError { Error = "restart must be no, always or unless-stopped", ErrorCode = "bad_request", ExitCode = 2 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var editor = vm.ConnectionEditor!;
        editor.Name = "api"; editor.ServicePort = "4000";
        await vm.SaveConnectionAsync();
        Assert.Same(editor, vm.ConnectionEditor);
        Assert.Equal("名稱已改為 api，其他設定未儲存：輸入的內容不被接受：restart must be no, always or unless-stopped", editor.Status);
        Assert.Equal(("api", "編輯連線：api", "api", "4000"), (editor.OriginalName, editor.Title, editor.Name, editor.ServicePort));
        // The list shows the rename the daemon saved.
        Assert.Equal(("api", 3000), (vm.Connections.Single().Name, vm.Connections.Single().ServicePort));

        // Saving again replaces the settings under the new name, with no second rename.
        workspace.Api.UpdateConnectionError = null;
        await vm.SaveConnectionAsync();
        Assert.Null(vm.ConnectionEditor);
        Assert.Equal(["rename-connection web api", "update-connection api"], workspace.Api.ConfigWrites);
        Assert.Equal(4000, vm.Connections.Single().ServicePort);
    }

    [AvaloniaFact]
    public async Task TheNameIsLockedOnlyWhileATunnelRunsUnderIt()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Connections.Add(new Connection { Name = "api", ServicePort = 5000 });
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "web", State = "reconnecting" });
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "api", State = "failed" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");

        await vm.EditConnectionAsync(vm.Connections.Single(c => c.Name == "web"));
        Assert.Equal((true, false, true), (vm.ConnectionEditor!.TunnelRunning, vm.ConnectionEditor.NameEditable, vm.ConnectionEditor.RenameBlocked));
        // The tunnel stops while the form is open: the next tunnel list unlocks the name.
        workspace.Api.Tunnels[0] = workspace.Api.Tunnels[0] with { State = "stopped" };
        await vm.RefreshAsync();
        Assert.Equal((false, true, false), (vm.ConnectionEditor.TunnelRunning, vm.ConnectionEditor.NameEditable, vm.ConnectionEditor.RenameBlocked));
        vm.CancelConnectionEditCommand.Execute(null);

        // A failed tunnel does not hold the name (the daemon counts connecting, connected and reconnecting).
        await vm.EditConnectionAsync(vm.Connections.Single(c => c.Name == "api"));
        Assert.True(vm.ConnectionEditor!.NameEditable);
        vm.CancelConnectionEditCommand.Execute(null);

        // A new connection's name is always typed in, whatever runs.
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "db", State = "connected" });
        await vm.RefreshAsync();
        vm.NewConnectionCommand.Execute(null);
        Assert.Equal((true, false), (vm.ConnectionEditor!.NameEditable, vm.ConnectionEditor.RenameBlocked));
        vm.ConnectionEditor.Name = "db2"; vm.ConnectionEditor.ServicePort = "6000";
        await vm.SaveConnectionAsync();
        Assert.Equal(["add-connection db2"], workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task DeletingNeedsConfirmation()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Servers.Add(new ServerInfo { Name = "work", Host = "https://work.example", DeviceKey = "none" });
        var vm = workspace.ViewModel;
        vm.ConfirmAsync = _ => Task.FromResult(false);
        await vm.AttachAsync("fake-endpoint");
        await vm.DeleteConnectionAsync(vm.Connections[0]);
        await vm.DeleteServerAsync(vm.Servers[0]);
        Assert.Empty(workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task ServerIsCreatedEditedMadeDefaultAndRemoved()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AttachAsync("fake-endpoint");

        vm.NewServerCommand.Execute(null);
        vm.ServerEditor!.Name = "work"; vm.ServerEditor.Host = "https://work.example";
        await vm.SaveServerAsync();
        Assert.Null(vm.ServerEditor);
        Assert.Equal("work", Assert.Single(vm.Servers).Name);

        vm.EditServerCommand.Execute(vm.Servers[0]);
        Assert.Equal(("work", "https://work.example", false), (vm.ServerEditor!.Name, vm.ServerEditor.Host, vm.ServerEditor.IsNew));
        vm.ServerEditor.Host = "https://new.example";
        await vm.SaveServerAsync();
        Assert.Equal("https://new.example", vm.Servers.Single().Host);

        await vm.UseServerAsync(vm.Servers[0]);
        Assert.True(vm.Servers.Single().Current);

        await vm.DeleteServerAsync(vm.Servers[0]);
        Assert.Empty(vm.Servers);
        Assert.Equal(["add-server work https://work.example", "update-server work https://new.example", "use-server work", "remove-server work"], workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task DisconnectAllStopsEveryTunnelAfterConfirmation()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "a", State = "connected" });
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "b", State = "connected" });
        var vm = workspace.ViewModel;
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AttachAsync("fake-endpoint");
        await vm.DisconnectAllAsync();
        Assert.Equal(1, workspace.Api.DisconnectAllCount);
        Assert.All(workspace.Api.Tunnels, t => Assert.Equal("stopped", t.State));
    }

    [AvaloniaFact]
    public async Task MissingCliIsReportedAndFoundOnceTheInstallerPutsItOnThePath()
    {
        await using var workspace = new TestWorkspace();
        workspace.InstalledCli = null;
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        Assert.True(vm.CliMissing);
        Assert.Equal("找不到 qalum CLI，請執行 Qalum 安裝程式。", vm.CliPath);
        // Desktop works through the daemon API; a missing CLI is reported, it does not block that.
        Assert.True(vm.Online);

        // Installing the CLI is the installer's job; Desktop only notices it afterwards.
        var installed = Path.Combine(workspace.DirectoryPath, "bin", "qalum");
        workspace.InstalledCli = installed;
        vm.Navigate("settings");
        Assert.False(vm.CliMissing);
        Assert.Equal(installed, vm.CliPath);
    }

    [AvaloniaFact]
    public async Task ConfigurationEventsReloadOnlyWhatChanged()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers.Add(new ServerInfo { Name = "work", Host = "https://work.example", DeviceKey = "none" });
        workspace.Api.Credentials.Add(new CredentialInfo { Server = "work", Host = "https://work.example", State = "none" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var tunnelLists = workspace.Api.Calls["tunnels"];

        // `qalum config connection add --global` in a terminal: the daemon notices and says so.
        workspace.Api.Connections.Add(new Connection { Name = "from-cli", ServicePort = 5000 });
        workspace.Api.SendEvent("{\"type\":\"config\",\"action\":\"changed\",\"resource\":\"connections\",\"time\":\"2026-11-28T10:00:00Z\"}");
        await UntilAsync(() => vm.Connections.Any(c => c.Name == "from-cli"));

        var serverLists = workspace.Api.Calls["servers"];
        workspace.Api.Servers.Add(new ServerInfo { Name = "home", Host = "https://home.example", DeviceKey = "none" });
        workspace.Api.Credentials.Add(new CredentialInfo { Server = "home", Host = "https://home.example", State = "none" });
        workspace.Api.SendEvent("{\"type\":\"config\",\"action\":\"changed\",\"resource\":\"servers\",\"time\":\"2026-11-28T10:00:01Z\"}");
        await UntilAsync(() => vm.Servers.Any(s => s.Name == "home") && vm.Credentials.Any(c => c.Server == "home") && vm.RemoteServers.Any(r => r.Server == "home"));

        workspace.Api.Credentials = workspace.Api.Credentials.Select(c => c.Server == "work" ? c with { Stored = true, State = "approved" } : c).ToList();
        workspace.Api.SendEvent("{\"type\":\"credentials\",\"action\":\"changed\",\"time\":\"2026-11-28T10:00:02Z\"}");
        await UntilAsync(() => vm.Credentials.Single(c => c.Server == "work").Stored);

        workspace.Api.RemoteStatuses.Add(new RemoteStatus { Server = "work", Paired = true, Enabled = true, State = "connected" });
        workspace.Api.SendEvent("{\"type\":\"remote\",\"action\":\"changed\",\"time\":\"2026-11-28T10:00:03Z\"}");
        await UntilAsync(() => vm.RemoteServers.Single(r => r.Server == "work").Enabled);

        // None of these re-listed tunnels, and only the server event re-listed servers.
        Assert.Equal(tunnelLists, workspace.Api.Calls["tunnels"]);
        Assert.Equal(serverLists + 1, workspace.Api.Calls["servers"]);
    }

    [AvaloniaFact]
    public async Task DiagnosticsComeFromTheDaemonAndAreShownInSettings()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Diagnostics = [new DiagnosticResult { Check = "config", Status = "ok", Message = "readable" }, new DiagnosticResult { Check = "server:work", Status = "fail", Message = "unreachable" }];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("settings");
        var window = new MainWindow(vm) { Width = 1220, Height = 850 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var run = window.FindControl<Button>("DiagnosticsButton")!;
            Assert.True(run.IsEffectivelyEnabled);
            run.Command!.Execute(null);
            await UntilAsync(() => !vm.Busy);
            Dispatcher.UIThread.RunJobs();
            Assert.Equal(1, workspace.Api.Calls["diagnostics"]);
            Assert.Equal(2, vm.DiagnosticResults.Count);
            Assert.Contains("1 個項目失敗", vm.Notice);
            Assert.True(window.FindControl<ItemsControl>("DiagnosticResultList")!.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task RemoteManagementSwitchKeepsRemoteEnabledAndNeedsConfirmation()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers.Add(new ServerInfo { Name = "work", Host = "https://work.example", DeviceKey = "approved" });
        workspace.Api.Servers.Add(new ServerInfo { Name = "old", Host = "https://old.example", DeviceKey = "approved" });
        workspace.Api.RemoteStatuses.Add(new RemoteStatus { Server = "work", Paired = true, Enabled = true, State = "connected", ManageConnections = false });
        workspace.Api.RemoteStatuses.Add(new RemoteStatus { Server = "old", Paired = true, Enabled = false, State = "off" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var work = vm.RemoteServers.Single(r => r.Server == "work");
        Assert.True(work.HasManageSwitch);
        Assert.False(work.ManageSwitch);
        // A daemon that does not report the switch offers none.
        Assert.False(vm.RemoteServers.Single(r => r.Server == "old").HasManageSwitch);

        vm.ConfirmAsync = _ => Task.FromResult(false);
        await vm.SetRemoteManageAsync(work, true);
        Assert.Empty(workspace.Api.ManageSwitches);

        string? question = null;
        vm.ConfirmAsync = message => { question = message; return Task.FromResult(true); };
        await vm.SetRemoteManageAsync(work, true);
        Assert.Equal(("work", true, true), Assert.Single(workspace.Api.ManageSwitches));
        Assert.Contains("loopback", question);
        Assert.True(vm.RemoteServers.Single(r => r.Server == "work").ManageSwitch);

        // Turning Remote off keeps the management switch as it is.
        await vm.SetRemoteAsync(vm.RemoteServers.Single(r => r.Server == "work"), false);
        Assert.Equal(("work", false, true), workspace.Api.ManageSwitches[^1]);
        Assert.Empty(workspace.Api.RemoteSwitches);
    }

    [AvaloniaFact]
    public async Task OfflineWindowExplainsWhatToDoAndOffersOnlyTheBootEntryStart()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("no daemon");
        workspace.InstalledCli = null;
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        var window = new MainWindow(vm) { Width = 1220, Height = 850 };
        try
        {
            foreach (var page in new[] { "tunnels", "settings" })
            {
                vm.Navigate(page);
                window.Show(); Dispatcher.UIThread.RunJobs();
                Assert.True(window.FindControl<TextBlock>("DaemonHelpText")!.IsEffectivelyVisible);
                Assert.True(window.FindControl<Border>("CliMissingBanner")!.IsEffectivelyVisible);
                var labels = window.GetLogicalDescendants().OfType<Button>().Where(b => b is not Avalonia.Controls.Primitives.ToggleButton && b.IsEffectivelyVisible).Select(b => b.Content as string ?? "").ToList();
                if (page == "settings") Assert.Contains("停止 daemon", labels);
                // DT-070: the one way to start is asking the OS to run the boot entry; nothing runs the CLI or re-detects it.
                Assert.Single(labels, l => l.Contains("啟動"));
                Assert.Contains("啟動 daemon", labels);
                Assert.DoesNotContain(labels, l => l.Contains("偵測"));
                Assert.DoesNotContain(window.GetLogicalDescendants().OfType<CheckBox>(), c => (c.Content as string ?? "").Contains("autostart"));
            }
        }
        finally { window.Close(); }
    }

    private static async Task UntilAsync(Func<bool> done)
    {
        using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, deadline.Token);
    }

    [AvaloniaFact]
    public async Task ConnectionsAndServersPagesOfferCreateEditDelete()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Servers.Add(new ServerInfo { Name = "work", Host = "https://work.example", DeviceKey = "none" });
        workspace.Api.Credentials.Add(new CredentialInfo { Server = "work", Host = "https://work.example", State = "none" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("connections");
        var window = new MainWindow(vm) { Width = 1220, Height = 850 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.True(window.FindControl<Button>("NewConnectionButton")!.IsEffectivelyEnabled);
            var labels = window.GetLogicalDescendants().OfType<Button>().Where(b => b.IsEffectivelyVisible).Select(b => b.Content as string).ToList();
            Assert.Contains("編輯", labels); Assert.Contains("刪除", labels);

            vm.Navigate("servers"); Dispatcher.UIThread.RunJobs();
            Assert.True(window.FindControl<Button>("NewServerButton")!.IsEffectivelyEnabled);
            Assert.Equal(["開啟主控台", "編輯位址", "設為預設", "移除伺服器"], ServerPageTests.OpenMenu(window, "work"));
        }
        finally { window.Close(); }
    }
}
