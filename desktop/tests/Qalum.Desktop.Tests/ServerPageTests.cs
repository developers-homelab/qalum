using Avalonia;
using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Controls.Primitives;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Input;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>V3: the servers page lists servers like the tunnels page, with one main action per row and the rest in "⋯".</summary>
public sealed class ServerPageTests
{
    [AvaloniaFact]
    public async Task EachRowShowsOneMainActionByStateAndAnApprovedRowHasNoLogin()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.Empty(MainActions(window, "approved-srv"));
            Assert.Equal(["登入"], MainActions(window, "none-srv"));
            Assert.Equal(["重新登入"], MainActions(window, "pending-srv"));
            Assert.Equal(["重新登入"], MainActions(window, "invalid-srv"));
            // Nothing on any row says "登入" next to an approved key, and nothing else crowds the row.
            var approvedRow = RowButtons(window, "approved-srv").Where(b => b.IsEffectivelyVisible).ToArray();
            Assert.Equal("⋯", Assert.Single(approvedRow).Content);
            Assert.Equal("approved-srv 的更多操作", AutomationProperties.GetName(approvedRow[0]));
            Assert.Equal("重新登入 pending-srv", AutomationProperties.GetName(RowButtons(window, "pending-srv").Single(b => b.IsEffectivelyVisible && !IsMenuButton(b))));
            // The status column carries the account of an approved key.
            Assert.Contains(window.GetVisualDescendants().OfType<TextBlock>(), t => t.IsEffectivelyVisible && t.Text == "已儲存 · 已核准 · Alice");
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task MenuOffersOnlyWhatTheKeyStateAllows()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.Equal(["開啟主控台", "編輯位址", "設為預設", "移除伺服器"], OpenMenu(window, "none-srv"));
            Assert.Equal(["開啟主控台", "登出並移除金鑰", "編輯位址", "設為預設", "移除伺服器"], OpenMenu(window, "pending-srv"));
            // approved-srv is the default server: "設為預設" is left out, not disabled.
            Assert.Equal(["開啟主控台", "切換帳號／換新金鑰", "登出並移除金鑰", "編輯位址", "移除伺服器"], OpenMenu(window, "approved-srv"));
            Assert.Equal(["開啟主控台", "登出並移除金鑰", "編輯位址", "設為預設", "移除伺服器"], OpenMenu(window, "invalid-srv"));
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task MenuOpensFromTheKeyboardAndItsEntriesRunTheRowsAction()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var more = MenuButton(window, "pending-srv");
            more.Focus(NavigationMethod.Tab);
            window.KeyPressQwerty(PhysicalKey.Enter, RawInputModifiers.None);
            window.KeyReleaseQwerty(PhysicalKey.Enter, RawInputModifiers.None);
            Dispatcher.UIThread.RunJobs();
            var menu = Assert.IsType<MenuFlyout>(FlyoutBase.GetAttachedFlyout(more));
            Assert.True(menu.IsOpen);
            var logout = menu.Items.OfType<MenuItem>().Single(i => Equals(i.Header, "登出並移除金鑰"));
            Assert.Equal("登出並移除金鑰", AutomationProperties.GetName(logout));
            string? confirmation = null;
            vm.ConfirmAsync = message => { confirmation = message; return Task.FromResult(true); };
            logout.Command!.Execute(logout.CommandParameter);
            await UntilAsync(() => workspace.Api.Logouts.Count == 1 && !vm.Busy);
            Assert.Contains("pending-srv", confirmation);
            Assert.Equal("pending-srv", workspace.Api.Logouts.Single());
            menu.Hide();
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task HeaderHasOneAddButtonAndNoLogoutOrSeparateLogin()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.Null(window.FindControl<Button>("LogoutButton"));
            var visible = window.GetVisualDescendants().OfType<Button>().Where(b => b.IsEffectivelyVisible).Select(b => b.Content as string).ToArray();
            Assert.DoesNotContain("＋ 登入伺服器", visible);
            Assert.DoesNotContain(visible, x => x is not null && x.StartsWith("登出", StringComparison.Ordinal));
            var add = window.FindControl<Button>("NewServerButton")!;
            Assert.Equal("＋ 新增伺服器", add.Content);
            Assert.True(add.IsEffectivelyEnabled);
            // The selected server's details sit below the list, as on the tunnels page.
            vm.SelectedCredential = vm.Credentials.Single(c => c.Server == "invalid-srv");
            Dispatcher.UIThread.RunJobs();
            var details = window.FindControl<Border>("ServerDetails")!;
            Assert.True(details.IsEffectivelyVisible);
            var texts = details.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible).Select(t => t.Text).ToArray();
            Assert.Contains("金鑰種類", texts); Assert.Contains("裝置金鑰", texts);
            Assert.Contains("金鑰 ID", texts); Assert.Contains("SHA256 指紋", texts); Assert.Contains("帳號", texts);
            Assert.Contains("the saved device credential is unusable; log in again", texts);
            var list = window.FindControl<ListBox>("CredentialList")!;
            Assert.True(details.TranslatePoint(default, window)!.Value.Y > list.TranslatePoint(default, window)!.Value.Y);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ActionsAreDisabledWhileBusyAndWhenOffline()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var more = MenuButton(window, "none-srv");
            var login = RowButtons(window, "none-srv").Single(b => !IsMenuButton(b));
            Assert.True(more.IsEffectivelyEnabled && login.IsEffectivelyEnabled);
            var held = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            var operation = vm.RunOperationAsync(() => held.Task);
            Dispatcher.UIThread.RunJobs();
            Assert.False(more.IsEffectivelyEnabled || login.IsEffectivelyEnabled);
            held.SetResult(); await operation;
            Dispatcher.UIThread.RunJobs();
            Assert.True(more.IsEffectivelyEnabled);
            await vm.DisposeAsync();
            Dispatcher.UIThread.RunJobs();
            Assert.False(more.IsEffectivelyEnabled || login.IsEffectivelyEnabled);
            Assert.Empty(workspace.Api.Logouts);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task EmptyPageSaysWhetherNothingIsSavedOrTheDaemonIsAway()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        vm.Navigate("servers");
        // Before the first attempt has ended nothing is known yet (V11).
        Assert.Equal("正在連接 daemon…", vm.ServersEmptyTitle);
        Assert.Equal(MainViewModel.UnavailableDescription, vm.ServersEmptyDescription);
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var empty = window.FindControl<StackPanel>("ServersEmpty")!;
            Assert.True(empty.IsEffectivelyVisible);
            Assert.Contains(empty.GetVisualDescendants().OfType<TextBlock>(), t => t.Text == "還沒有已存伺服器");
            var add = empty.GetVisualDescendants().OfType<Button>().Single();
            Assert.True(add.IsEffectivelyVisible && add.IsEffectivelyEnabled);
            add.Command!.Execute(add.CommandParameter);
            Assert.NotNull(vm.ServerEditor);
            Assert.True(vm.ServerEditor!.IsNew);
            vm.CancelServerEditCommand.Execute(null);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task AddingAServerWithLoginNowStartsTheLoginOfTheSavedServer()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewServerCommand.Execute(null);
        Assert.True(vm.ServerEditor!.LoginAfterSave);
        vm.ServerEditor.Name = "work"; vm.ServerEditor.Host = "https://work.example.com";
        await vm.SaveServerAsync();
        await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
        Assert.Equal("work", Assert.Single(workspace.Api.Servers).Name);
        var request = workspace.Api.LoginRequest!;
        // The server is saved first, so the login names it and never a new name (the daemon refuses one).
        Assert.Equal("work", request.Server);
        Assert.Null(request.Name);
        Assert.False(request.NewKey);
        Assert.True(vm.LoginOpen);
        Assert.True(vm.LoginRunning);
        Assert.Equal("work", vm.LoginServer);
        await vm.CancelLoginAsync();
        await UntilAsync(() => !vm.LoginRunning);
    }

    [AvaloniaFact]
    public async Task AddingAServerWithoutLoginNowOnlySavesIt()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewServerCommand.Execute(null);
        vm.ServerEditor!.Name = "work"; vm.ServerEditor.Host = "https://work.example.com"; vm.ServerEditor.LoginAfterSave = false;
        await vm.SaveServerAsync();
        Assert.Equal("work", Assert.Single(workspace.Api.Servers).Name);
        Assert.False(workspace.Api.LoginStarted.Task.IsCompleted);
        Assert.False(vm.LoginOpen);
        // Editing an address never logs in, whatever the box said.
        vm.EditServerCommand.Execute(vm.Servers.Single());
        Assert.False(vm.ServerEditor!.IsNew);
        vm.ServerEditor.Host = "https://new.example.com";
        await vm.SaveServerAsync();
        Assert.False(workspace.Api.LoginStarted.Task.IsCompleted);
    }

    [AvaloniaFact]
    public async Task AddDialogOffersLoginNowCheckedOnlyWhenAdding()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Servers.Add(new ServerInfo { Name = "work", Host = "https://work.example.com" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewServerCommand.Execute(null);
        var window = new ServerEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var box = window.FindControl<CheckBox>("LoginAfterSaveInput")!;
            Assert.True(box.IsEffectivelyVisible);
            Assert.True(box.IsChecked);
            Assert.Equal("新增後立即登入", box.Content);
        }
        finally { window.Close(); vm.CancelServerEditCommand.Execute(null); }
        vm.EditServerCommand.Execute(vm.Servers.Single());
        window = new ServerEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.False(window.FindControl<CheckBox>("LoginAfterSaveInput")!.IsEffectivelyVisible);
        }
        finally { window.Close(); vm.CancelServerEditCommand.Execute(null); }
    }

    [AvaloniaFact]
    public async Task LoginWindowLogsInToTheSavedServerWithoutAskingForAnAddress()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 1220, Height = 1200 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var relogin = RowButtons(window, "invalid-srv").Single(b => !IsMenuButton(b));
            relogin.Command!.Execute(relogin.CommandParameter);
            Dispatcher.UIThread.RunJobs();
            var login = Assert.Single(window.OwnedWindows.OfType<LoginWindow>());
            Assert.Equal("invalid-srv", vm.LoginServer);
            Assert.False(vm.LoginNewKey);
            var names = login.GetVisualDescendants().OfType<TextBox>().Select(AutomationProperties.GetName).ToArray();
            Assert.DoesNotContain("伺服器名稱或網址", names);
            Assert.DoesNotContain("新伺服器名稱", names);
            login.Close();
            await UntilAsync(() => !vm.LoginOpen);
            // "切換帳號／換新金鑰" is the same login with a new key.
            var change = OpenMenuItems(window, "approved-srv").Single(i => Equals(i.Header, "切換帳號／換新金鑰"));
            change.Command!.Execute(change.CommandParameter);
            Dispatcher.UIThread.RunJobs();
            Assert.True(vm.LoginNewKey);
            Assert.Equal("approved-srv", vm.LoginServer);
            window.OwnedWindows.OfType<LoginWindow>().Single().Close();
            await UntilAsync(() => !vm.LoginOpen);
        }
        finally { window.Close(); }
    }

    internal static TestWorkspace CreateWorkspace()
    {
        var workspace = new TestWorkspace();
        string[] states = ["none", "pending", "approved", "invalid"];
        workspace.Api.Servers = states.Select(s => new ServerInfo { Name = s + "-srv", Host = $"https://{s}.example.com", DeviceKey = s, Current = s == "approved" }).ToList();
        workspace.Api.Credentials =
        [
            new() { Server = "none-srv", Host = "https://none.example.com", State = "none" },
            new() { Server = "pending-srv", Host = "https://pending.example.com", Stored = true, State = "pending", Kind = "device_key", Fingerprint = "SHA256:pending" },
            new() { Server = "approved-srv", Host = "https://approved.example.com", Stored = true, State = "approved", Kind = "device_key", KeyId = "key_approved", Fingerprint = "SHA256:approved", Account = new Account { Id = "account-1", DisplayName = "Alice" } },
            new() { Server = "invalid-srv", Host = "https://invalid.example.com", Stored = true, State = "invalid", Kind = "device_key", Problem = "the saved device credential is unusable; log in again" }
        ];
        return workspace;
    }

    internal static Button[] RowButtons(Window window, string server) =>
        window.FindControl<ListBox>("CredentialList")!.GetVisualDescendants().OfType<Button>()
            .Where(b => b.DataContext is CredentialRow row && row.Server == server).ToArray();
    private static bool IsMenuButton(Button button) => Equals(button.Content, "⋯");
    internal static Button MenuButton(Window window, string server) => RowButtons(window, server).Single(IsMenuButton);
    private static string[] MainActions(Window window, string server) =>
        RowButtons(window, server).Where(b => b.IsEffectivelyVisible && !IsMenuButton(b)).Select(b => (string)b.Content!).ToArray();

    /// <summary>Clicks a row's "⋯" and returns the open menu's entries.</summary>
    internal static MenuItem[] OpenMenuItems(Window window, string server)
    {
        var button = MenuButton(window, server);
        button.RaiseEvent(new Avalonia.Interactivity.RoutedEventArgs(Button.ClickEvent));
        Dispatcher.UIThread.RunJobs();
        var menu = Assert.IsType<MenuFlyout>(FlyoutBase.GetAttachedFlyout(button));
        Assert.True(menu.IsOpen);
        var items = menu.Items.OfType<MenuItem>().ToArray();
        menu.Hide();
        Dispatcher.UIThread.RunJobs();
        return items;
    }
    internal static string[] OpenMenu(Window window, string server) => OpenMenuItems(window, server).Select(i => (string)i.Header!).ToArray();

    private static async Task UntilAsync(Func<bool> done)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!done()) await Task.Delay(10, timeout.Token);
    }
}
