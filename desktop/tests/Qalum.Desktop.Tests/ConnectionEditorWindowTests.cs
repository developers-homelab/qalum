using Avalonia;
using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>V4: the connection form (new and edit) separates what is public from the local service.</summary>
public sealed class ConnectionEditorWindowTests
{
    [AvaloniaFact]
    public async Task FormHasPublicAndLocalServiceSectionsWithoutExampleValues()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var publicSection = window.FindControl<TextBlock>("PublicSection")!;
            var localSection = window.FindControl<TextBlock>("LocalServiceSection")!;
            Assert.Equal(("公開", "本機服務"), (publicSection.Text, localSection.Text));
            var app = window.FindControl<TextBox>("AppInput")!;
            var port = window.FindControl<TextBox>("PortInput")!;
            var protocol = window.FindControl<ComboBox>("ProtocolInput")!;
            // The prefix sits under "公開", the port and the protocol under "本機服務".
            Assert.True(Top(publicSection, window) < Top(app, window) && Top(app, window) < Top(localSection, window));
            Assert.True(Top(localSection, window) < Top(port, window) && Top(port, window) < Top(protocol, window));
            Assert.True(string.IsNullOrEmpty(app.PlaceholderText));
            Assert.True(string.IsNullOrEmpty(port.PlaceholderText));
            Assert.Equal("", app.Text);
            Assert.Equal("", port.Text);
            var texts = window.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible).Select(t => t.Text ?? "").ToArray();
            Assert.Contains(texts, t => t.Contains("留空時由伺服器分配隨機前綴") && t.Contains("http 或 https 由伺服器決定"));
            Assert.Contains("埠（必填）", texts);
            Assert.Contains(texts, t => t.Contains("127.0.0.1"));
            Assert.Contains("本機服務是否使用 TLS", texts);
            Assert.Equal(["http（不使用 TLS）", "https（使用 TLS）"], protocol.ItemsSource!.Cast<OptionLabel>().Select(o => o.Label));
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task SniAndCertificateCheckShowOnlyForAnHttpsLocalService()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var sni = window.FindControl<TextBox>("SniInput")!;
            var verify = window.FindControl<CheckBox>("TlsVerifyInput")!;
            Assert.Equal(0, vm.ConnectionEditor!.ProtocolIndex);
            Assert.False(sni.IsEffectivelyVisible);
            Assert.False(verify.IsEffectivelyVisible);
            window.FindControl<ComboBox>("ProtocolInput")!.SelectedIndex = 1;
            Dispatcher.UIThread.RunJobs();
            Assert.True(vm.ConnectionEditor.UsesTls);
            Assert.True(sni.IsEffectivelyVisible);
            Assert.True(verify.IsEffectivelyVisible);
            vm.ConnectionEditor.ProtocolIndex = 0;
            Dispatcher.UIThread.RunJobs();
            Assert.False(sni.IsEffectivelyVisible);
            Assert.False(verify.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task RetentionLimitsShowOnlyWithRequestInspection()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000, ServiceProtocol = "https", ServiceSni = "app.local", ServiceTlsVerify = true, Inspect = true, InspectMaxEntries = 5 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var limits = window.FindControl<Grid>("InspectLimits")!;
            Assert.True(limits.IsEffectivelyVisible);
            // Editing an https connection shows its TLS options filled in.
            Assert.True(window.FindControl<TextBox>("SniInput")!.IsEffectivelyVisible);
            Assert.Equal("app.local", window.FindControl<TextBox>("SniInput")!.Text);
            vm.ConnectionEditor!.Inspect = false;
            Dispatcher.UIThread.RunJobs();
            Assert.False(limits.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task SaveAndCancelStayVisibleAtTheSmallestWindow()
    {
        await using var workspace = new TestWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        vm.ConnectionEditor!.ProtocolIndex = 1; vm.ConnectionEditor.Inspect = true;
        foreach (var height in new double[] { 720, 460 })
        {
            var window = new ConnectionEditorWindow(vm) { Height = height };
            try
            {
                window.Show(); Dispatcher.UIThread.RunJobs();
                foreach (var name in new[] { "SaveButton", "CancelButton" })
                {
                    var button = window.FindControl<Button>(name)!;
                    Assert.True(button.IsEffectivelyVisible);
                    var bottom = button.TranslatePoint(new Point(0, button.Bounds.Height), window)!.Value.Y;
                    Assert.True(bottom <= window.Bounds.Height, $"{name} ends at {bottom}, window is {window.Bounds.Height}");
                }
            }
            finally { window.Close(); }
        }
    }

    [Fact]
    public void AMissingPortIsAskedForAndHiddenTlsValuesAreKept()
    {
        var editor = new ConnectionEditorViewModel { Name = "web" };
        Assert.Null(editor.ToRequest());
        Assert.Equal("請輸入本機服務的埠。", editor.Status);
        editor.ServicePort = "abc";
        Assert.Null(editor.ToRequest());
        Assert.Equal("本機服務的埠必須是數字。", editor.Status);
        editor.ServicePort = "3000";
        var request = editor.ToRequest()!;
        Assert.Equal(("http", 3000, "", ""), (request.ServiceProtocol, request.ServicePort, request.App, request.ServiceHost));
        // An http service sends what the CLI's flags would: the default SNI, no certificate check.
        Assert.Equal(("localhost", false), (request.ServiceSni, request.ServiceTlsVerify));
    }

    // --- V5: renaming from the form ---

    [AvaloniaFact]
    public async Task TheNameTypedIntoTheEditFormRenamesBeforeTheOtherSettingsAreSaved()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var name = window.FindControl<TextBox>("NameInput")!;
            Assert.True(name.IsEffectivelyEnabled);
            Assert.False(window.FindControl<TextBlock>("RenameBlockedNote")!.IsEffectivelyVisible);
            name.Text = "api";
            window.FindControl<TextBox>("PortInput")!.Text = "4000";
            Dispatcher.UIThread.RunJobs();
            await vm.SaveConnectionAsync();
            Assert.Equal(["rename-connection web api", "update-connection api"], workspace.Api.ConfigWrites);
            Assert.Equal(4000, workspace.Api.LastConnectionRequest!.ServicePort);
            Assert.Null(vm.ConnectionEditor);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ARefusedRenameShowsTheReasonInTheOpenForm()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Connections.Add(new Connection { Name = "api", ServicePort = 5000 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single(c => c.Name == "web"));
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            window.FindControl<TextBox>("NameInput")!.Text = "api";
            Dispatcher.UIThread.RunJobs();
            await vm.SaveConnectionAsync();
            Dispatcher.UIThread.RunJobs();
            var status = window.FindControl<TextBlock>("EditorStatus")!;
            Assert.True(status.IsEffectivelyVisible);
            Assert.Equal("已有同名的連線，請換一個名稱。", status.Text);
            Assert.NotNull(vm.ConnectionEditor);
            Assert.Equal("api", window.FindControl<TextBox>("NameInput")!.Text);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ARenamedConnectionWhoseSettingsWereRefusedIsShownUnderItsNewName()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.UpdateConnectionError = new DaemonApiException(System.Net.HttpStatusCode.BadRequest,
            new ApiError { Error = "inspect limits must not be negative", ErrorCode = "bad_request", ExitCode = 2 });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            window.FindControl<TextBox>("NameInput")!.Text = "api";
            Dispatcher.UIThread.RunJobs();
            await vm.SaveConnectionAsync();
            Dispatcher.UIThread.RunJobs();
            var texts = window.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible).Select(t => t.Text ?? "").ToArray();
            Assert.Contains("編輯連線：api", texts);
            Assert.StartsWith("名稱已改為 api，其他設定未儲存：", window.FindControl<TextBlock>("EditorStatus")!.Text);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ARunningTunnelDisablesTheNameAndSaysWhyUntilItStops()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Connections.Add(new Connection { Name = "web", ServicePort = 3000 });
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "web", State = "connected" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.EditConnectionAsync(vm.Connections.Single());
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var name = window.FindControl<TextBox>("NameInput")!;
            var note = window.FindControl<TextBlock>("RenameBlockedNote")!;
            Assert.False(name.IsEffectivelyEnabled);
            Assert.True(note.IsEffectivelyVisible);
            Assert.Equal("通道執行中無法改名，請先停止通道。", note.Text);
            // The other settings stay editable.
            Assert.True(window.FindControl<TextBox>("PortInput")!.IsEffectivelyEnabled);

            await vm.DisconnectAsync(vm.VisibleTunnels.Single());
            Dispatcher.UIThread.RunJobs();
            Assert.True(name.IsEffectivelyEnabled);
            Assert.False(note.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ANewConnectionsNameIsTypedInEvenWhileTunnelsRun()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.Tunnels.Add(new TunnelInfo { Name = "web", State = "connected" });
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            Assert.True(window.FindControl<TextBox>("NameInput")!.IsEffectivelyEnabled);
            Assert.False(window.FindControl<TextBlock>("RenameBlockedNote")!.IsEffectivelyVisible);
        }
        finally { window.Close(); }
    }

    private static double Top(Control control, Window window) => control.TranslatePoint(default, window)!.Value.Y;
}
