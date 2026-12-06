using System.Net;
using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.LogicalTree;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// Folders (local configs through `dir` and `scope`) and stacks (ST-), from Desktop, through the daemon (API 1.2).
/// The fake daemon resolves directories and runs stacks the way the contract says the daemon does.
/// </summary>
public sealed class FolderAndStackTests
{
    private static readonly string Shop = Path.Combine(Path.GetTempPath(), "qalum-desktop-shop");

    private static TestWorkspace WithShop(out FakeLocalConfig local)
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "approved" }];
        workspace.Api.Connections = [new Connection { Name = "notes", ServicePort = 8080 }];
        local = workspace.Api.AddLocalConfig(Shop);
        local.Servers.Add(new ServerInfo { Name = "staging", Host = "https://staging.example.com", DeviceKey = "none" });
        local.Connections.Add(new Connection { Name = "web", ServiceAuto = true, ServiceDir = "web", App = "shop" });
        return workspace;
    }

    [AvaloniaFact]
    public async Task AFolderIsFoundByTheDaemonKeptByItsRootAndShowsTheMergedConfigWithSources()
    {
        await using var workspace = WithShop(out _);
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.PickFolderAsync = () => Task.FromResult<string?>(Path.Combine(Shop, "web"));
        await vm.AddFolderAsync();

        // The daemon walked up from the chosen directory; Desktop keeps the root it found, in its own settings.json.
        Assert.Contains($"find {Path.Combine(Shop, "web")}", workspace.Api.DirRequests);
        var folder = Assert.Single(vm.Folders);
        Assert.Equal(Shop, folder.Root);
        Assert.Equal([Shop], workspace.Store.Load().Folders!);
        Assert.Equal($"已加入資料夾：{Shop}", vm.Notice);

        // The merged view (CD-091): the local config's entries and the user config's, each with where it comes from.
        Assert.Equal(["notes:使用者層", "web:目錄層"], folder.Connections.Select(c => $"{c.Name}:{c.SourceLabel}"));
        Assert.Equal(["staging:目錄層", "work:使用者層"], folder.Servers.Select(s => $"{s.Name}:{s.SourceLabel}"));
        Assert.Equal("自動 port · 在 web 找 · 任何 port", folder.Connections.Single(c => c.Name == "web").Target);
        Assert.True(folder.Servers.Single(s => s.Name == "staging").NeedsLogin);
        Assert.Contains($"connections {Shop} merged", workspace.Api.DirRequests);

        // The list outlives Desktop: a new start reads the same folders.
        await using var again = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        Assert.Equal([Shop], again.Folders.Select(f => f.Root));

        // Adding it again only selects it; removing it touches nothing but Desktop's list.
        await vm.AddFolderAsync();
        Assert.Single(vm.Folders);
        Assert.Equal($"這個資料夾已在清單中：{Shop}", vm.Notice);
        vm.RemoveFolder(folder);
        Assert.Empty(vm.Folders);
        Assert.Empty(workspace.Store.Load().Folders!);
        Assert.Empty(workspace.Api.ConfigWrites);
    }

    [AvaloniaFact]
    public async Task WithoutALocalConfigDesktopOffersToCreateOneAfterShowingTheFullPath()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var repo = Path.Combine(Path.GetTempPath(), "qalum-desktop-new-repo");
        vm.PickFolderAsync = () => Task.FromResult<string?>(repo);
        var asked = new List<string>();
        vm.ConfirmAsync = question => { asked.Add(question); return Task.FromResult(false); };

        await vm.AddFolderAsync();
        var question = Assert.Single(asked);
        Assert.Contains(repo, question);
        Assert.Contains(Path.Combine(repo, ".qalum", "config"), question);
        Assert.Empty(workspace.Api.Inits);
        Assert.Empty(vm.Folders);

        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AddFolderAsync();
        Assert.Equal(repo, Assert.Single(workspace.Api.Inits).Dir);
        Assert.Equal(repo, Assert.Single(vm.Folders).Root);
        Assert.Equal($"已建立目錄層設定：{Path.Combine(repo, ".qalum", "config")}", vm.Notice);
    }

    [AvaloniaFact]
    public async Task AFoldersWritesGoBackToTheConfigEachEntryCameFrom()
    {
        await using var workspace = WithShop(out var local);
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.AttachAsync("fake-endpoint");
        var folder = Assert.Single(vm.Folders);
        Assert.True(folder.Loaded);

        // A new connection of a folder goes into its local config, an automatic port included (CD-094).
        vm.NewFolderConnectionCommand.Execute(folder);
        var editor = vm.ConnectionEditor!;
        Assert.True(editor.AllowsAuto);
        editor.Name = "api"; editor.ServiceAuto = true; editor.ServiceDir = "api"; editor.ServicePortRange = "3000-3099";
        await vm.SaveConnectionAsync();
        Assert.Null(vm.ConnectionEditor);
        Assert.Equal("add-connection api @local", workspace.Api.ConfigWrites[^1]);
        var request = workspace.Api.LastConnectionRequest!;
        Assert.Equal((0, true, "api", "3000-3099"), (request.ServicePort, request.ServiceAuto, request.ServiceDir, request.ServicePortRange));
        Assert.Contains(folder.Connections, c => c.Name == "api" && c.IsLocal);

        // An entry of the user config is changed there (scope=global); its form offers no automatic port.
        await vm.EditFolderConnectionAsync(folder.Connections.Single(c => c.Name == "notes"));
        editor = vm.ConnectionEditor!;
        Assert.False(editor.AllowsAuto);
        editor.ServicePort = "8081";
        await vm.SaveConnectionAsync();
        Assert.Equal("update-connection notes @global", workspace.Api.ConfigWrites[^1]);
        Assert.Equal(8081, workspace.Api.Connections.Single(c => c.Name == "notes").ServicePort);

        // Renaming and deleting a local entry stay in the local config.
        await vm.EditFolderConnectionAsync(folder.Connections.Single(c => c.Name == "api"));
        vm.ConnectionEditor!.Name = "backend";
        await vm.SaveConnectionAsync();
        Assert.Equal(["rename-connection api backend @local", "update-connection backend @local"], workspace.Api.ConfigWrites.TakeLast(2));
        await vm.DeleteFolderConnectionAsync(folder.Connections.Single(c => c.Name == "backend"));
        Assert.Equal("remove-connection backend @local", workspace.Api.ConfigWrites[^1]);

        // Servers: a new one in the local config (no "log in after saving"), the folder's server chosen there.
        vm.NewFolderServerCommand.Execute(folder);
        Assert.False(vm.ServerEditor!.OffersLogin);
        vm.ServerEditor.Name = "qa"; vm.ServerEditor.Host = "https://qa.example.com";
        await vm.SaveServerAsync();
        Assert.Equal("add-server qa https://qa.example.com @local", workspace.Api.ConfigWrites[^1]);
        await vm.UseFolderServerAsync(folder.Servers.Single(s => s.Name == "work"));
        Assert.Equal("use-server work @local", workspace.Api.ConfigWrites[^1]);
        Assert.Equal("work", local.CurrentServer);
        Assert.Equal("這個資料夾的連線使用伺服器：work", folder.CurrentServerText);
        await vm.DeleteFolderServerAsync(folder.Servers.Single(s => s.Name == "staging"));
        Assert.Equal("remove-server staging @local", workspace.Api.ConfigWrites[^1]);
        // No write ever went to the user config without the folder's directory.
        Assert.All(workspace.Api.ConfigWrites, w => Assert.Contains(" @", w));
    }

    [AvaloniaFact]
    public async Task AFolderReadAgainShowsWhatChangedAndAFolderWithoutItsConfigSaysSo()
    {
        await using var workspace = WithShop(out var local);
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        await vm.AttachAsync("fake-endpoint");
        var folder = vm.Folders.Single();
        Assert.Equal("2 條連線 · 2 台伺服器", folder.Summary);

        // The daemon does not watch local configs: an edit made elsewhere shows up when Desktop reads again.
        local.Connections.Add(new Connection { Name = "docs", ServicePort = 4000 });
        await vm.ReloadFoldersAsync();
        Assert.Contains(folder.Connections, c => c.Name == "docs");

        workspace.Api.LocalConfigs.Clear();
        await vm.ReloadFoldersAsync();
        Assert.True(folder.HasProblem);
        Assert.Contains(".qalum/config", folder.Problem);
        Assert.Empty(folder.Connections);
        // The state column says why in a word; the detail is under the row.
        Assert.Equal("沒有目錄層設定", folder.Summary);
        Assert.False(folder.CanReveal);
    }

    [AvaloniaFact]
    public async Task SeveralAutomaticPortCandidatesAreChosenFromThenSentWithThePid()
    {
        await using var workspace = WithShop(out _);
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        await vm.AttachAsync("fake-endpoint");
        AutoCandidate[] candidates = [new() { Port = 5173, Pid = 777, Process = "node", Cwd = Path.Combine(Shop, "web") }, new() { Port = 9229, Pid = 778, Process = "node", Cwd = Shop }];
        workspace.Api.ConnectFailure = (_, pid) => pid is null ? TestDaemon.Error(HttpStatusCode.Conflict, "auto_port_ambiguous", "2 servers listen", candidates) : null;
        var shown = new List<(string What, int Count)>();
        vm.ChooseCandidateAsync = (what, list) => { shown.Add((what, list.Count)); return Task.FromResult<AutoCandidate?>(null); };
        var web = vm.Folders.Single().Connections.Single(c => c.Name == "web");

        // Cancelling the choice opens nothing.
        await vm.ConnectFolderAsync(web);
        Assert.Equal([("web", Shop, (int?)null)], workspace.Api.FolderConnects);
        Assert.DoesNotContain(workspace.Api.Tunnels, t => t.Name == "web");

        vm.ChooseCandidateAsync = (what, list) => { shown.Add((what, list.Count)); return Task.FromResult<AutoCandidate?>(list[0]); };
        await vm.ConnectFolderAsync(web);
        Assert.Equal(("web", Shop, (int?)777), workspace.Api.FolderConnects[^1]);
        Assert.All(shown, s => Assert.Equal(2, s.Count));
        Assert.Contains(Shop, shown[0].What);
        Assert.Equal("tunnels", vm.Page);
        Assert.Equal("已連線：web", vm.Notice);
    }

    [AvaloniaFact]
    public async Task AFolderServerWithoutAKeyLogsInByAddressAndName()
    {
        await using var workspace = WithShop(out var local);
        local.CurrentServer = "staging";
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        await vm.AttachAsync("fake-endpoint");
        workspace.Api.ConnectFailure = (_, _) => TestDaemon.Error(HttpStatusCode.Unauthorized, "not_logged_in", "staging has no device key");
        await vm.ConnectFolderAsync(vm.Folders.Single().Connections.Single(c => c.Name == "web"));
        Assert.True(vm.LoginOpen);
        Assert.Equal("staging", vm.LoginServer);
        _ = vm.BeginLoginAsync();
        await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        // Not in the user config: the address, and the name to save it under (CD-092).
        Assert.Equal(("https://staging.example.com", "staging"), (workspace.Api.LoginRequest!.Server, workspace.Api.LoginRequest.Name));
        await vm.CancelLoginAsync();
    }

    private static StackInfo ShopStack(string file) => new()
    {
        Name = "shop", File = file, Dir = Path.GetDirectoryName(file)!, CurrentServer = "work",
        Connections =
        [
            new StackConnection { Name = "api", TunnelName = "shop-api", State = "closed" },
            new StackConnection { Name = "web", TunnelName = "shop-web", State = "closed", ServiceAuto = true, DependsOn = ["api"] },
            new StackConnection { Name = "inspector", TunnelName = "shop-inspector", State = "closed", Profiles = ["debug"] }
        ]
    };

    [AvaloniaFact]
    public async Task AStackIsAddedFromItsFileThenUpWithItsProfilesAndDown()
    {
        await using var workspace = new TestWorkspace();
        var file = Path.Combine(Shop, "qalum-compose.yaml");
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.True(vm.NoStacks);

        vm.PickStackFileAsync = () => Task.FromResult<string?>(file);
        await vm.AddStackAsync();
        Assert.Equal($"add {file}", Assert.Single(workspace.Api.StackOps));
        // The stack just added is expanded to show its connections; a row is otherwise collapsed.
        Assert.True(vm.Stacks.Single(s => s.Name == "qalum-desktop-shop").Expanded);

        workspace.Api.StackList = [ShopStack(file)];
        await vm.RefreshAsync();
        var stack = vm.Stacks.Single(s => s.Name == "shop");
        Assert.Equal(file, stack.File);
        Assert.Equal(["debug"], stack.Profiles.Select(p => p.Name));
        stack.Profiles.Single().Selected = true;

        await vm.UpStackAsync(stack);
        Assert.Equal("up shop profiles=debug pids= detach=", workspace.Api.StackOps[^1]);
        Assert.Equal("連線組 shop 已開啟。", vm.Notice);
        stack = vm.Stacks.Single(s => s.Name == "shop");
        Assert.Equal(["api:已連線", "web:已連線", "inspector:已連線"], stack.Connections.Select(c => $"{c.Name}:{c.StateLabel}"));
        // The chosen profile is kept across the list being read again.
        Assert.True(stack.Profiles.Single().Selected);
        var web = stack.Connections.Single(c => c.Name == "web");
        Assert.Equal(("shop-web", "https://shop-web.example.com"), (web.TunnelName, web.Public));
        Assert.Equal("通道名稱：shop-web", web.TunnelTip);

        // One connection stops by its tunnel's full name; down takes the rest.
        await vm.StopStackConnectionAsync(web);
        Assert.Equal("shop-web", workspace.Api.Disconnects[^1]);
        await vm.DownStackAsync(vm.Stacks.Single(s => s.Name == "shop"));
        Assert.Equal("down shop", workspace.Api.StackOps[^1]);
        Assert.All(vm.Stacks.Single(s => s.Name == "shop").Connections, c => Assert.Equal("未開啟", c.StateLabel));
    }

    [AvaloniaFact]
    public async Task AnUpAsksForTheCandidateOfTheConnectionNamedAndForALoginWhenAKeyIsMissing()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "none" }];
        var file = Path.Combine(Shop, "qalum-compose.yaml");
        workspace.Api.StackList = [ShopStack(file)];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        AutoCandidate[] candidates = [new() { Port = 5173, Pid = 777 }, new() { Port = 5174, Pid = 778 }];
        workspace.Api.UpFailure = request => request.Pids?.ContainsKey("web") == true ? null
            : TestDaemon.Error(HttpStatusCode.Conflict, "auto_port_ambiguous", "2 servers listen", candidates, "web");
        var asked = new List<string>();
        vm.ChooseCandidateAsync = (what, list) => { asked.Add(what); return Task.FromResult<AutoCandidate?>(list[1]); };

        await vm.UpStackAsync(vm.Stacks.Single());
        Assert.Equal("連線組 shop 的連線 web 找到多個正在 listen 的服務，請選擇一個。", Assert.Single(asked));
        Assert.Equal("up shop profiles= pids=web:778 detach=", workspace.Api.StackOps[^1]);

        // 401 not_logged_in: the login window of the server the up opens on (the file's currentServer).
        workspace.Api.UpFailure = _ => TestDaemon.Error(HttpStatusCode.Unauthorized, "not_logged_in", "work has no device key");
        await vm.UpStackAsync(vm.Stacks.Single());
        Assert.True(vm.LoginOpen);
        Assert.Equal("work", vm.LoginServer);
        await vm.CancelLoginAsync();

        // A server only the stack file has: the daemon names it with its address (APIError.server), and the login takes both.
        workspace.Api.UpFailure = _ => new DaemonApiException(HttpStatusCode.Unauthorized, new ApiError
        { Error = "staging has no device key", ErrorCode = "not_logged_in", ExitCode = 3, Server = new ServerRequest { Name = "staging", Host = "https://staging.example.com" } });
        await vm.UpStackAsync(vm.Stacks.Single());
        Assert.Equal("staging", vm.LoginServer);
        _ = vm.BeginLoginAsync();
        await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.Equal(("https://staging.example.com", "staging"), (workspace.Api.LoginRequest!.Server, workspace.Api.LoginRequest.Name));
        await vm.CancelLoginAsync();

        // A connection that fails stops the run; the error names it.
        workspace.Api.UpFailure = _ => TestDaemon.Error(HttpStatusCode.BadGateway, "server_unreachable", "dial tcp: refused", connection: "api");
        await vm.RunOperationAsync(() => vm.UpStackAsync(vm.Stacks.Single()));
        Assert.StartsWith("連線 api 沒有開成", vm.Error);
    }

    [AvaloniaFact]
    public async Task RemovingAStackSaysItGoesDownFirstAndTheFileStays()
    {
        await using var workspace = new TestWorkspace();
        var file = Path.Combine(Shop, "qalum-compose.yaml");
        workspace.Api.StackList = [ShopStack(file)];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var asked = new List<string>();
        vm.ConfirmAsync = question => { asked.Add(question); return Task.FromResult(asked.Count > 1); };

        await vm.RemoveStackAsync(vm.Stacks.Single());
        Assert.Empty(workspace.Api.StackOps);
        Assert.Contains("先關閉", asked[0]);
        Assert.Contains(file, asked[0]);
        Assert.Contains("不會被修改或刪除", asked[0]);

        await vm.RemoveStackAsync(vm.Stacks.Single());
        Assert.Equal("remove shop", Assert.Single(workspace.Api.StackOps));
        Assert.True(vm.NoStacks);
    }

    [AvaloniaTheory]
    [InlineData("stack_exists", HttpStatusCode.Conflict, "已有同名的連線組")]
    [InlineData("stack_invalid", HttpStatusCode.BadRequest, "compose 檔有問題")]
    [InlineData("stack_file_not_found", HttpStatusCode.NotFound, "找不到 compose 檔")]
    public async Task AStackTheDaemonRefusesIsExplainedInDesktopsWords(string code, HttpStatusCode status, string words)
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        workspace.Api.AddStackError = TestDaemon.Error(status, code, "/home/me/shop/qalum-compose.yaml: line 3: unknown key servies");
        vm.PickStackFileAsync = () => Task.FromResult<string?>(Path.Combine(Shop, "qalum-compose.yaml"));
        await vm.RunOperationAsync(vm.AddStackAsync);
        Assert.Contains(words, vm.Error);
        Assert.Contains("line 3", vm.Error);
    }

    [AvaloniaFact]
    public async Task TheFileIsShownInTheFileManagerOnlyWhenItIsThere()
    {
        await using var workspace = new TestWorkspace();
        var file = Path.Combine(Shop, "qalum-compose.yaml");
        workspace.Api.StackList = [ShopStack(file)];
        var vm = workspace.ViewModel;
        var exists = false;
        vm.FileExists = _ => exists;
        await vm.AttachAsync("fake-endpoint");
        var stack = vm.Stacks.Single();
        Assert.False(stack.FileExists);
        Assert.Contains("找不到 compose 檔", stack.RevealHelp);
        vm.RevealStackFile(stack);
        Assert.Empty(workspace.Platform.Revealed);
        Assert.Contains(file, vm.Error);

        exists = true;
        await vm.RefreshAsync();
        stack = vm.Stacks.Single();
        Assert.True(stack.FileExists);
        vm.RevealStackFile(stack);
        Assert.Equal([file], workspace.Platform.Revealed);
    }

    [AvaloniaFact]
    public async Task AStacksTunnelsAreGroupedUnderItAndShowTheirShortNames()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels =
        [
            new TunnelInfo { Name = "shop-web", State = "connected", Stack = "shop", StackConnection = "web" },
            new TunnelInfo { Name = "notes", State = "connected" },
            // Ownership is the field, not the name: "shop-web-api" of the stack "shop-web" is not "shop"'s.
            new TunnelInfo { Name = "shop-web-api", State = "connected", Stack = "shop-web", StackConnection = "api" },
            new TunnelInfo { Name = "shop-api", State = "connected", Stack = "shop", StackConnection = "api" },
            new TunnelInfo { Name = "docs", State = "connected" }
        ];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.Equal(["notes", "docs", "web", "api", "api"], vm.VisibleTunnels.Select(t => t.DisplayName));
        Assert.Equal([false, false, true, false, true], vm.VisibleTunnels.Select(t => t.StartsGroup));
        Assert.Equal(["", "", "連線組 shop", "連線組 shop", "連線組 shop-web"], vm.VisibleTunnels.Select(t => t.GroupHeading));
        Assert.Equal("通道名稱：shop-web-api（連線組 shop-web）", vm.VisibleTunnels[^1].NameTip);

        vm.Search = "shop-web";
        Assert.Equal(["shop-web", "shop-web-api"], vm.VisibleTunnels.Select(t => t.Name));
    }

    [AvaloniaFact]
    public async Task TheFolderAndStackPagesRenderAndOfferNoRemote()
    {
        await using var workspace = WithShop(out _);
        workspace.Api.StackList = [ShopStack(Path.Combine(Shop, "qalum-compose.yaml"))];
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        vm.FileExists = _ => false;
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            vm.Navigate("folders");
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("資料夾", vm.PageTitle);
            // A row is collapsed until its chevron is pressed; then its connections and servers show under it.
            Assert.False(Named<Border>(window, "FolderDetails").IsEffectivelyVisible);
            vm.Folders.Single().Expanded = true;
            Dispatcher.UIThread.RunJobs();
            Assert.True(Named<Border>(window, "FolderDetails").IsEffectivelyVisible);
            Assert.Equal(["notes", "web"], Named<ItemsControl>(window, "FolderConnectionList").Items.OfType<FolderConnectionRow>().Select(c => c.Name));

            vm.Navigate("stacks");
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("連線組", vm.PageTitle);
            // The row shows the file by its directory; the full path is in the tip.
            var path = Named<TextBlock>(window, "StackFilePath");
            Assert.Equal(Path.Combine("qalum-desktop-shop", "qalum-compose.yaml"), path.Text);
            Assert.Equal(Path.Combine(Shop, "qalum-compose.yaml"), ToolTip.GetTip(path));
            // One start/stop button: ▶ while nothing runs, ■ hidden; "▾" for the file's profiles.
            Assert.True(Named<Button>(window, "UpStackButton").IsEffectivelyVisible);
            Assert.False(Named<Button>(window, "DownStackButton").IsEffectivelyVisible);
            Assert.True(Named<Button>(window, "StackProfilesButton").IsEffectivelyVisible);
            // "▾" lists the profiles; its button closes the list and ups the stack with the checked ones.
            var profilesButton = Named<Button>(window, "StackProfilesButton");
            var flyout = (Flyout)profilesButton.Flyout!;
            flyout.ShowAt(profilesButton);
            Dispatcher.UIThread.RunJobs();
            Assert.True(flyout.IsOpen);
            var list = (StackPanel)flyout.Content!;
            list.GetLogicalDescendants().OfType<CheckBox>().Single(c => c.Content as string == "debug").IsChecked = true;
            list.GetLogicalDescendants().OfType<Button>().Single(b => b is not CheckBox).RaiseEvent(new Avalonia.Interactivity.RoutedEventArgs(Button.ClickEvent));
            Dispatcher.UIThread.RunJobs();
            Assert.False(flyout.IsOpen);
            Assert.Equal("up shop profiles=debug pids= detach=", workspace.Api.StackOps[^1]);

            vm.Stacks.Single().Expanded = true;
            Dispatcher.UIThread.RunJobs();
            Assert.True(Named<TextBlock>(window, "StackFileMissing").IsEffectivelyVisible);
            // ST-031: the stacks page has nothing of Remote.
            var stackPage = window.FindControl<Border>("StackPage")!;
            Assert.DoesNotContain(stackPage.GetVisualDescendants().OfType<Button>(), b => (b.Content as string ?? "").Contains("Remote"));
            // The page offers no "重新整理": the stacks follow the daemon's events.
            Assert.DoesNotContain(stackPage.GetVisualDescendants().OfType<Button>(), b => b.Content as string == "重新整理");
        }
        finally { window.Close(); }
    }

    /// <summary>A control inside a row template, which the window's own name scope does not hold.</summary>
    private static T Named<T>(Control root, string name) where T : Control =>
        root.GetVisualDescendants().OfType<T>().First(c => c.Name == name);

    [AvaloniaFact]
    public async Task AStackRowHasOneStartStopButtonAndItsMenuTheRest()
    {
        await using var workspace = new TestWorkspace();
        var file = Path.Combine(Shop, "qalum-compose.yaml");
        workspace.Api.StackList = [ShopStack(file) with { Orphans = [new TunnelInfo { Name = "shop-old", State = "connected", Stack = "shop", StackConnection = "old" }] }];
        var vm = workspace.ViewModel;
        var copied = new List<string>();
        vm.CopyTextAsync = text => { copied.Add(text); return Task.CompletedTask; };
        vm.FileExists = _ => false;
        await vm.AttachAsync("fake-endpoint");
        var stack = vm.Stacks.Single();
        Assert.False(stack.Expanded);
        Assert.Equal((true, false, true), (stack.ShowUp, stack.ShowDown, stack.ShowProfiles));
        Assert.Equal("預設", new StackRow(ShopStack(file) with { CurrentServer = null }, true, new HashSet<string>(), new HashSet<string>()).ServerLabel);
        Assert.Equal("work", stack.ServerLabel);

        // Nothing runs but an orphan is left: "關閉" is in the menu, since the row's button is ▶.
        var menu = vm.StackMenu(stack);
        Assert.Equal(["在檔案總管中顯示", "複製路徑", "關閉", "移除"], menu.Select(m => m.Label));
        Assert.False(menu[0].Enabled);
        Assert.Contains("找不到 compose 檔", menu[0].Tip);
        Assert.True(menu[^1].Danger);
        menu[1].Command.Execute(menu[1].Parameter);
        await Task.Yield();
        Assert.Equal([file], copied);

        // The expanded state outlives the list being read again.
        stack.Expanded = true;
        await vm.UpStackAsync(stack);
        stack = vm.Stacks.Single();
        Assert.True(stack.Expanded);
        Assert.Equal((false, true), (stack.ShowUp, stack.ShowDown));
        Assert.DoesNotContain(vm.StackMenu(stack), m => m.Label == "關閉");
    }

    [AvaloniaFact]
    public async Task OneConnectionOfAStackIsOpenedByNameEvenWithAProfile()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.StackList = [ShopStack(Path.Combine(Shop, "qalum-compose.yaml"))];
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var inspector = vm.Stacks.Single().Connections.Single(c => c.Name == "inspector");
        Assert.True(inspector.CanStart);
        Assert.Equal("profile：debug", inspector.Profiles);

        await vm.StartStackConnectionAsync(inspector);
        Assert.Equal("up shop profiles= pids= detach= connections=inspector", workspace.Api.StackOps[^1]);
        Assert.Equal("已連線：shop-inspector", vm.Notice);
        var connections = vm.Stacks.Single().Connections;
        Assert.Equal(["api:未開啟", "web:未開啟", "inspector:已連線"], connections.Select(c => $"{c.Name}:{c.StateLabel}"));
        Assert.False(connections.Single(c => c.Name == "inspector").CanStart);

        // The public address opens in the browser.
        vm.OpenUrlCommand.Execute(connections.Single(c => c.Name == "inspector").Public);
        Assert.Equal(["https://shop-inspector.example.com"], workspace.Platform.BrowserUrls);
    }

    [AvaloniaFact]
    public async Task AFoldersConnectionSaysWhetherItRunsFromThatFolderAndStopsByItsTunnel()
    {
        await using var workspace = WithShop(out _);
        workspace.Store.Save(new DesktopSettings(Folders: [Shop]));
        var elsewhere = Path.Combine(Path.GetTempPath(), "qalum-desktop-elsewhere");
        workspace.Api.Tunnels =
        [
            // "web" of this folder's local config, opened from this folder.
            new TunnelInfo { Name = "web", State = "connected", Scope = "local", Dir = Shop, Public = "https://shop.example.com" },
            // "notes" of the user config.
            new TunnelInfo { Name = "notes", State = "reconnecting", Scope = "global" }
        ];
        await using var vm = new MainViewModel(workspace.Platform, workspace.Store, clientFactory: _ => workspace.Api, locateCli: () => null,
            resolveEndpoint: () => new DaemonEndpoint("fake-endpoint", "/fake/.qalum"));
        await vm.AttachAsync("fake-endpoint");
        var folder = vm.Folders.Single();
        Assert.False(folder.Expanded);
        var web = folder.Connections.Single(c => c.Name == "web");
        Assert.Equal((true, false, "已連線", "https://shop.example.com"), (web.Running, web.CanConnect, web.StateLabel, web.Public));
        Assert.True(folder.Connections.Single(c => c.Name == "notes").Running);

        // A tunnel of the same name opened from another folder is not this folder's.
        workspace.Api.Tunnels = [new TunnelInfo { Name = "web", State = "connected", Scope = "local", Dir = elsewhere }];
        await vm.RefreshAsync();
        web = folder.Connections.Single(c => c.Name == "web");
        Assert.Equal((false, true, "未開啟"), (web.Running, web.CanConnect, web.StateLabel));

        workspace.Api.Tunnels = [new TunnelInfo { Name = "web", State = "connected", Scope = "local", Dir = Shop }];
        await vm.RefreshAsync();
        await vm.StopFolderConnectionAsync(folder.Connections.Single(c => c.Name == "web"));
        Assert.Equal("web", workspace.Api.Disconnects[^1]);

        // The menus: the folder's (show its config, take it off the list), a connection's and a server's.
        Assert.Equal(["在檔案總管中顯示", "從清單移除"], vm.FolderMenu(folder).Select(m => m.Label));
        Assert.Equal(["編輯", "刪除"], vm.FolderConnectionMenu(folder.Connections[0]).Select(m => m.Label));
        Assert.Equal(["設為這個資料夾的伺服器", "編輯", "刪除"], vm.FolderServerMenu(folder.Servers.Single(s => s.Name == "staging")).Select(m => m.Label));
        vm.FileExists = _ => true;
        vm.RevealFolder(folder);
        Assert.Equal([folder.File], workspace.Platform.Revealed);
    }

    [Fact]
    public void FolderSettingsKeepOnlyAbsoluteDistinctPaths()
    {
        var directory = Path.Combine(Path.GetTempPath(), "qalum-desktop-folders-" + Guid.NewGuid().ToString("N"));
        try
        {
            var store = new SettingsStore(directory);
            store.Save(new DesktopSettings(Folders: [Shop, "relative/repo", Shop, " "]));
            Assert.Equal([Shop], store.Load().Folders!);
            Assert.Null(new DesktopSettings().Validated().Folders);
        }
        finally { if (Directory.Exists(directory)) Directory.Delete(directory, recursive: true); }
    }
}
