using System.Net;
using Avalonia;
using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Controls.Documents;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;
using Avalonia.Input;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// V9: the Remote page lists servers like the servers page (a summary per row) and holds the switches, pairing,
/// device ID, last error and the per-connection "允許" switches in the selected server's details below.
/// </summary>
public sealed class RemotePageTests
{
    private const string Refused = "the server refused the Remote channel (403 forbidden): remote is not allowed for this account";

    [AvaloniaFact]
    public async Task TheListShowsOnlyEachServersSummary()
    {
        await using var workspace = CreateWorkspace();
        var (vm, window) = await OpenAsync(workspace);
        try
        {
            var list = window.FindControl<ListBox>("RemoteList")!;
            var rows = list.GetVisualDescendants().OfType<ListBoxItem>().ToArray();
            Assert.Equal(2, rows.Length);
            // No switch or button on a row: they are all in the details.
            Assert.Empty(rows.SelectMany(r => r.GetVisualDescendants()).OfType<Button>());
            Assert.Empty(rows.SelectMany(r => r.GetVisualDescendants()).OfType<ToggleSwitch>());
            var work = Texts(rows[0]);
            Assert.Equal(["work", "https://work.example.com", "重新連線中", "伺服器拒絕連線（HTTP 403）"], work);
            Assert.Equal(["personal", "https://personal.example.com", "尚未配對"], Texts(rows[1]));
            // The daemon's own words and the device ID stay out of the list.
            Assert.DoesNotContain(work, t => t.Contains("refused") || t.Contains("rd_work"));
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task TheSelectedServersDetailsHoldItsSwitchesStateAndLastError()
    {
        await using var workspace = CreateWorkspace();
        var (vm, window) = await OpenAsync(workspace);
        try
        {
            var details = window.FindControl<Border>("RemoteDetails")!;
            var list = window.FindControl<ListBox>("RemoteList")!;
            Assert.True(details.IsEffectivelyVisible);
            Assert.True(details.TranslatePoint(default, window)!.Value.Y > list.TranslatePoint(default, window)!.Value.Y + list.Bounds.Height);
            var remote = window.FindControl<ToggleSwitch>("RemoteSwitch")!;
            var manage = window.FindControl<ToggleSwitch>("ManageSwitch")!;
            Assert.True(remote.IsChecked);
            Assert.True(remote.IsEffectivelyEnabled);
            Assert.Equal("work 的 Remote", AutomationProperties.GetName(remote));
            Assert.True(manage.IsEffectivelyVisible);
            Assert.False(manage.IsChecked);
            Assert.Equal("允許 work 遠端管理連線", AutomationProperties.GetName(manage));
            var texts = Texts(details);
            Assert.Contains("重新連線中", texts);
            Assert.Contains("rd_work", texts);
            Assert.Contains(texts, t => t.StartsWith("伺服器拒絕了這台電腦的 Remote 連線（HTTP 403）", StringComparison.Ordinal));
            // The original text is kept under "詳細".
            var more = window.FindControl<Expander>("RemoteErrorDetails")!;
            Assert.Equal("詳細", more.Header);
            more.IsExpanded = true; Dispatcher.UIThread.RunJobs();
            Assert.Contains(Refused, Texts(more));

            list.SelectedIndex = 1; Dispatcher.UIThread.RunJobs();
            Assert.Equal("personal", vm.SelectedRemote!.Server);
            Assert.False(remote.IsChecked);
            Assert.False(remote.IsEffectivelyEnabled); // Remote needs a pairing first.
            Assert.False(manage.IsEffectivelyVisible);
            Assert.False(window.FindControl<TextBlock>("RemoteErrorExplanation")!.IsEffectivelyVisible);
            Assert.False(more.IsEffectivelyVisible);
            Assert.Contains("尚未配對", Texts(details));
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task PairingIsOfferedOnlyForAnUnpairedServer()
    {
        await using var workspace = CreateWorkspace();
        var (vm, window) = await OpenAsync(workspace);
        try
        {
            var pair = window.FindControl<Button>("PairRemoteButton")!;
            Assert.False(pair.IsEffectivelyVisible);
            Assert.DoesNotContain(window.GetVisualDescendants().OfType<Button>(), b => b.IsEffectivelyVisible && Equals(b.Content, "配對這台電腦"));
            window.FindControl<ListBox>("RemoteList")!.SelectedIndex = 1; Dispatcher.UIThread.RunJobs();
            Assert.True(pair.IsEffectivelyVisible && pair.IsEffectivelyEnabled);
            Assert.Equal("配對這台電腦", pair.Content);
            Assert.Equal("配對這台電腦與 personal", AutomationProperties.GetName(pair));
            pair.Command!.Execute(pair.CommandParameter);
            await workspace.Api.PairingStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
            Assert.Equal("personal", vm.PairingServer);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task CancellingTheConfirmationPutsEachSwitchBack()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.RemoteStatuses[0] = workspace.Api.RemoteStatuses[0] with { Enabled = false, State = "off", LastError = null };
        var (vm, window) = await OpenAsync(workspace);
        var questions = new List<string>();
        vm.ConfirmAsync = q => { questions.Add(q); return Task.FromResult(false); };
        try
        {
            // From the keyboard, as on the servers page: Tab to the switch, Space flips it.
            var remote = window.FindControl<ToggleSwitch>("RemoteSwitch")!;
            Assert.False(remote.IsChecked);
            remote.Focus(NavigationMethod.Tab);
            window.KeyPressQwerty(PhysicalKey.Space, RawInputModifiers.None);
            window.KeyReleaseQwerty(PhysicalKey.Space, RawInputModifiers.None);
            await SettledAsync(vm, () => questions.Count == 1);
            Assert.Contains("確定啟用", questions[0]);
            Assert.False(remote.IsChecked);
            Assert.False(vm.SelectedRemote!.RemoteSwitch);

            var manage = window.FindControl<ToggleSwitch>("ManageSwitch")!;
            manage.IsChecked = true;
            await SettledAsync(vm, () => questions.Count == 2);
            Assert.Contains("loopback", questions[1]);
            Assert.False(manage.IsChecked);

            var allowed = PermissionSwitch(window, "work-api");
            Assert.True(allowed.IsChecked);
            allowed.IsChecked = false;
            await SettledAsync(vm, () => questions.Count == 3);
            Assert.Contains("禁止後，work 無法遠端操作 work-api", questions[2]);
            Assert.True(allowed.IsChecked);

            Assert.Empty(workspace.Api.RemoteSwitches);
            Assert.Empty(workspace.Api.ManageSwitches);
            Assert.Empty(workspace.Api.PermissionChanges);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task ADaemonErrorPutsTheSwitchBackAndSaysWhy()
    {
        await using var workspace = CreateWorkspace();
        var (vm, window) = await OpenAsync(workspace);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        try
        {
            workspace.Api.RemoteError = new DaemonApiException(HttpStatusCode.UnprocessableEntity,
                new ApiError { Error = "this machine is not paired with \"work\"; run qalum remote on --server work", ErrorCode = "not_paired", ExitCode = 2 });
            var remote = window.FindControl<ToggleSwitch>("RemoteSwitch")!;
            Assert.True(remote.IsChecked);
            remote.IsChecked = false;
            await SettledAsync(vm, () => vm.HasError);
            Assert.True(remote.IsChecked);
            Assert.Equal("請先至 Remote 配對這台電腦，再啟用遠端操作。", vm.Error);

            vm.DismissErrorCommand.Execute(null);
            workspace.Api.RemoteError = new DaemonApiException(HttpStatusCode.InternalServerError,
                new ApiError { Error = "remote.json could not be written", ErrorCode = "config_unwritable", ExitCode = 2 });
            var allowed = PermissionSwitch(window, "work-web");
            allowed.IsChecked = true;
            await SettledAsync(vm, () => vm.HasError);
            Assert.False(allowed.IsChecked);
            Assert.Contains("remote.json could not be written", vm.Error);
            Assert.Empty(workspace.Api.PermissionChanges);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task EachAllowSwitchChangesItsOwnConnectionForItsOwnServer()
    {
        await using var workspace = CreateWorkspace();
        var (vm, window) = await OpenAsync(workspace);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        try
        {
            Assert.Equal(["work-web", "work-api", "work-auto"], vm.RemotePermissions.Select(p => p.Name));
            Assert.Equal("允許 work 遠端操作 work-web", AutomationProperties.GetName(PermissionSwitch(window, "work-web")));
            // A connection the server cannot operate cannot be allowed, and says why.
            Assert.False(PermissionSwitch(window, "work-auto").IsEffectivelyEnabled);
            Assert.Contains("auto needs local config", Texts(window.FindControl<Border>("RemotePermissionTable")!));

            PermissionSwitch(window, "work-web").IsChecked = true;
            await SettledAsync(vm, () => workspace.Api.PermissionChanges.Count == 1);
            Assert.Equal(("work", "work-web", true), Assert.Single(workspace.Api.PermissionChanges));
            Assert.True(PermissionSwitch(window, "work-web").IsChecked);
            Assert.True(PermissionSwitch(window, "work-api").IsChecked);
            Assert.False(PermissionSwitch(window, "work-auto").IsChecked);

            window.FindControl<ListBox>("RemoteList")!.SelectedIndex = 1;
            await UntilAsync(() => vm.RemotePermissions.All(p => p.Server == "personal") && vm.RemotePermissions.Count == 1);
            Dispatcher.UIThread.RunJobs();
            PermissionSwitch(window, "personal-web").IsChecked = true;
            await SettledAsync(vm, () => workspace.Api.PermissionChanges.Count == 2);
            Assert.Equal(("personal", "personal-web", true), workspace.Api.PermissionChanges[1]);
        }
        finally { window.Close(); }
    }

    [Theory]
    [InlineData(Refused, "伺服器拒絕連線（HTTP 403）")]
    [InlineData("the server refused the Remote channel (401 unauthorized)", "伺服器拒絕連線（HTTP 401）")]
    [InlineData("the server refused the Remote channel (404 not_found)", "伺服器拒絕連線（HTTP 404）")]
    [InlineData("the server refused the Remote channel (502 Bad Gateway)", "伺服器錯誤（HTTP 502）")]
    [InlineData("Post \"https://work.example.com/v1/remote/challenge\": dial tcp 10.0.0.5:443: connectex: No connection could be made because the target machine actively refused it.", "連不到伺服器")]
    [InlineData("Post \"https://work.example.com/v1/remote/challenge\": dial tcp 10.0.0.5:443: connect: connection refused", "連不到伺服器")]
    [InlineData("Post \"https://work.example.com/v1/remote/challenge\": dial tcp 10.0.0.5:443: i/o timeout", "連不到伺服器")]
    [InlineData("failed to get reader: failed to read frame header: EOF", "連不到伺服器")]
    [InlineData("the Remote channel closed", "連不到伺服器")]
    [InlineData("Post \"https://work.example.com/v1/remote/challenge\": dial tcp: lookup work.example.com: no such host", "這台電腦可能離線")]
    [InlineData("dial tcp 10.0.0.5:443: connect: network is unreachable", "這台電腦可能離線")]
    [InlineData("dial tcp 10.0.0.5:443: connectex: A socket operation was attempted to an unreachable network.", "這台電腦可能離線")]
    [InlineData("the server revoked this pairing: revoked from the console", "配對已被伺服器撤銷")]
    [InlineData("this machine is not paired with \"work\"; run qalum remote on --server work", "尚未配對")]
    [InlineData("the server greeted device rd_a (pairing 2); this machine is rd_b (pairing 3)", "無法連上 Remote")]
    [InlineData("the server sent a Remote message that is not JSON: unexpected EOF", "無法連上 Remote")]
    public void CommonErrorsBecomeChineseAndTheRestSayCannotReachRemote(string lastError, string summary)
    {
        var error = RemoteError.Describe(lastError);
        Assert.Equal(summary, error.Summary);
        Assert.DoesNotContain(lastError, error.Explanation); // the original goes to "詳細", not into the explanation
        var row = new RemoteRow(new ServerInfo { Name = "work", Host = "https://work.example.com" },
            new RemoteStatus { Server = "work", Paired = true, Enabled = true, State = "retrying", LastError = lastError });
        Assert.Equal(summary, row.ErrorSummary);
        Assert.Equal(lastError, row.LastError);
    }

    private static ToggleSwitch PermissionSwitch(Window window, string name) =>
        window.GetVisualDescendants().OfType<ToggleSwitch>().Single(t => t.DataContext is RemotePermissionRow p && p.Name == name);
    private static string[] Texts(Control root) => root.GetVisualDescendants().OfType<TextBlock>()
        .Where(t => t.IsEffectivelyVisible && t.TemplatedParent is null)
        .Select(t => t.Text ?? string.Concat(t.Inlines?.OfType<Run>().Select(r => r.Text) ?? [])).Where(t => t.Length > 0).ToArray();
    private static async Task SettledAsync(MainViewModel vm, Func<bool> condition)
    {
        await UntilAsync(() => condition() && !vm.Busy);
        Dispatcher.UIThread.RunJobs();
    }
    private static async Task UntilAsync(Func<bool> condition)
    {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!condition()) await Task.Delay(10, timeout.Token);
    }
    private static async Task<(MainViewModel, MainWindow)> OpenAsync(TestWorkspace workspace)
    {
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.Navigate("remote");
        var window = new MainWindow(vm) { Width = 1220, Height = 1100 };
        window.Show(); Dispatcher.UIThread.RunJobs();
        return (vm, window);
    }
    private static TestWorkspace CreateWorkspace()
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers =
        [
            new() { Name = "work", Host = "https://work.example.com", DeviceKey = "approved", Current = true },
            new() { Name = "personal", Host = "https://personal.example.com", DeviceKey = "approved" }
        ];
        workspace.Api.RemoteStatuses =
        [
            new() { Server = "work", Paired = true, Enabled = true, State = "retrying", DeviceId = "rd_work", LastError = Refused, ManageConnections = false },
            new() { Server = "personal", Paired = false, Enabled = false, State = "off", ManageConnections = false }
        ];
        workspace.Api.RemotePermissions["work"] =
        [
            new() { Name = "work-web", Available = true, Allowed = false, ServiceHost = "127.0.0.1", ServicePort = 3000, ServiceProtocol = "http" },
            new() { Name = "work-api", Available = true, Allowed = true, ServiceHost = "127.0.0.1", ServicePort = 8080, ServiceProtocol = "https" },
            new() { Name = "work-auto", Available = false, Allowed = false, ServicePort = 0, ServiceProtocol = "http", Reason = "auto needs local config" }
        ];
        workspace.Api.RemotePermissions["personal"] = [new() { Name = "personal-web", Available = true, Allowed = false, ServiceHost = "127.0.0.1", ServicePort = 5000, ServiceProtocol = "http" }];
        return workspace;
    }
}
