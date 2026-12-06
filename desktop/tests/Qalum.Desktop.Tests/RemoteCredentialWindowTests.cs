using Avalonia;
using Avalonia.Controls;
using Avalonia.Controls.Documents;
using Avalonia.Headless.XUnit;
using Avalonia.Interactivity;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class RemoteCredentialWindowTests
{
    [AvaloniaFact]
    public async Task RemoteListAndPermissionButtonsBindToSelectedServerAtMinimumSize()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("remote");
        var window = new MainWindow(vm) { Width = 980, Height = 740 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var list = window.FindControl<ListBox>("RemoteList")!;
            AssertInside(window, list);
            list.SelectedIndex = 1;
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("personal", vm.SelectedRemote!.Server);
            var permissionSwitch = window.GetVisualDescendants().OfType<ToggleSwitch>()
                .Single(b => b.DataContext is RemotePermissionRow p && p.Name == "personal-web");
            Assert.False(permissionSwitch.IsChecked);
            Assert.True(permissionSwitch.IsEffectivelyEnabled);
            window.FindControl<ScrollViewer>("RemoteDetailsScroll")!.ScrollToEnd(); Dispatcher.UIThread.RunJobs();
            AssertInside(window, permissionSwitch);
            permissionSwitch.IsChecked = true;
            await UntilAsync(() => workspace.Api.PermissionChanges.Count == 1 && !vm.Busy);
            Dispatcher.UIThread.RunJobs();
            Assert.Equal(("personal", "personal-web", true), workspace.Api.PermissionChanges.Single());
            Assert.True(vm.RemotePermissions.Single().Allowed);
            var toggle = window.FindControl<ToggleSwitch>("RemoteSwitch")!;
            Assert.Equal("personal 的 Remote", Avalonia.Automation.AutomationProperties.GetName(toggle));
            Assert.True(toggle.IsVisible);
            vm.ConfirmAsync = _ => Task.FromResult(true);
            toggle.IsChecked = true;
            await UntilAsync(() => workspace.Api.RemoteSwitches.Count == 1 && !vm.Busy);
            Assert.True(vm.SelectedRemote!.Enabled);
            await vm.RefreshAsync(); // The same snapshot path used by Remote polling.
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("personal", vm.SelectedRemote!.Server);
            Assert.Equal("personal", ((RemoteRow)list.SelectedItem!).Server);
            Assert.True(vm.SelectedRemote.Enabled);
            Assert.Equal("personal-web", vm.RemotePermissions.Single().Name);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task CredentialRowsShowPublicMetadataAndKeepSelectionAcrossRefresh()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("servers");
        var window = new MainWindow(vm) { Width = 980, Height = 740 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var list = window.FindControl<ListBox>("CredentialList")!;
            AssertInside(window, list);
            // Key metadata is in the selected server's details below the list; the row keeps the account.
            var details = window.FindControl<Border>("ServerDetails")!;
            var metadata = details.GetVisualDescendants().OfType<SelectableTextBlock>().Select(VisibleText).ToArray();
            Assert.Contains(metadata, x => x.Contains("key_work"));
            Assert.Contains(metadata, x => x.Contains("SHA256:public-work"));
            Assert.Contains(list.GetVisualDescendants().OfType<TextBlock>(), x => VisibleText(x).Contains("Alice"));
            list.SelectedIndex = 1;
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("personal", vm.SelectedCredential!.Server);
            await vm.RefreshAsync();
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("personal", vm.SelectedCredential!.Server);
            Assert.Equal("personal", ((CredentialRow)list.SelectedItem!).Server);
            Assert.Contains(details.GetVisualDescendants().OfType<SelectableTextBlock>().Select(VisibleText), x => x.Contains("key_personal"));
            var change = ServerPageTests.OpenMenuItems(window, "personal").Single(i => Equals(i.Header, "切換帳號／換新金鑰"));
            change.Command!.Execute(change.CommandParameter);
            Dispatcher.UIThread.RunJobs();
            Assert.True(vm.LoginNewKey);
            Assert.Equal("personal", vm.LoginServer);
            Assert.Single(window.OwnedWindows.OfType<LoginWindow>());
            window.OwnedWindows.OfType<LoginWindow>().Single().Close();
            await UntilAsync(() => !vm.LoginOpen);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task AppearanceLivesInTopRightModalAndReleasesFocusWhenClosed()
    {
        await using var workspace = new TestWorkspace();
        var window = new MainWindow(workspace.ViewModel) { Width = 980, Height = 740 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.DoesNotContain(window.GetVisualDescendants().OfType<ComboBox>(), x => x.Name == "DaylightPicker");
            var button = window.FindControl<Button>("AppearanceButton")!;
            AssertInside(window, button);
            var point = button.TranslatePoint(default, window)!.Value;
            Assert.True(point.X > window.Bounds.Width * .75);
            Assert.True(point.Y < 70);
            button.RaiseEvent(new RoutedEventArgs(Button.ClickEvent));
            Dispatcher.UIThread.RunJobs();
            var dialog = Assert.Single(window.OwnedWindows.OfType<AppearanceWindow>());
            var picker = dialog.FindControl<ComboBox>("DaylightPicker")!;
            picker.SelectedIndex = 3;
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("dusk", workspace.ViewModel.Daylight);
            Assert.Equal("dusk", workspace.Store.Load().Daylight);
            dialog.Close(); Dispatcher.UIThread.RunJobs();
            Assert.Empty(window.OwnedWindows.OfType<AppearanceWindow>());
            Assert.True(button.IsFocused);
            Assert.DoesNotContain(window.GetVisualDescendants().OfType<ComboBox>(), x => x.Name == "DaylightPicker");
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ClosingOwnedPairingWindowCancelsOnlyThePairingStream()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.PairingMessages = System.Threading.Channels.Channel.CreateUnbounded<RemotePairingEvent>();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        var window = new MainWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var pairing = vm.PairRemoteAsync(vm.SelectedRemote);
            await workspace.Api.PairingStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
            Dispatcher.UIThread.RunJobs();
            Assert.Single(window.OwnedWindows.OfType<RemotePairingWindow>()).Close();
            await pairing.WaitAsync(TimeSpan.FromSeconds(5));
            Assert.True(workspace.Api.PairingWasCancelled);
            Assert.False(vm.PairingOpen);
            Assert.True(vm.Online);
            Assert.Equal(0, workspace.Api.ShutdownCount);
        }
        finally { window.Close(); }
    }

    private static void AssertInside(Window window, Control control)
    {
        Assert.True(control.IsVisible);
        Assert.True(control.Bounds.Width > 0 && control.Bounds.Height > 0);
        var point = control.TranslatePoint(default, window)!.Value;
        Assert.True(point.X >= 0 && point.Y >= 0);
        Assert.True(point.X + control.Bounds.Width <= window.Bounds.Width + 1);
        Assert.True(point.Y + control.Bounds.Height <= window.Bounds.Height + 1);
    }
    private static string VisibleText(TextBlock text) => text.Text ?? string.Concat(text.Inlines?.OfType<Run>().Select(x => x.Text) ?? []);
    private static async Task UntilAsync(Func<bool> condition)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!condition()) await Task.Delay(10, timeout.Token);
    }
    private static TestWorkspace CreateWorkspace()
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers =
        [
            new() { Name = "work", Host = "https://work.example.com", DeviceKey = "approved", Current = true },
            new() { Name = "personal", Host = "https://personal.example.com", DeviceKey = "approved" }
        ];
        workspace.Api.RemoteStatuses = workspace.Api.Servers.Select(s => new RemoteStatus { Server = s.Name, Paired = true, State = "off", Enabled = false }).ToList();
        workspace.Api.RemotePermissions["work"] = [new() { Name = "work-web", Available = true, Allowed = false, ServiceHost = "127.0.0.1", ServicePort = 3000, ServiceProtocol = "http" }];
        workspace.Api.RemotePermissions["personal"] = [new() { Name = "personal-web", Available = true, Allowed = false, ServiceHost = "127.0.0.1", ServicePort = 8080, ServiceProtocol = "http" }];
        workspace.Api.Credentials = workspace.Api.Servers.Select(s => new CredentialInfo { Server = s.Name, Host = s.Host, Stored = true, State = "approved", KeyId = "key_" + s.Name, Fingerprint = "SHA256:public-" + s.Name, Account = new Account { Id = "account-1", DisplayName = "Alice" } }).ToList();
        return workspace;
    }
}
