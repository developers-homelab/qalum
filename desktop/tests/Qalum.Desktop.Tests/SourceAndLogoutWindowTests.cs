using Avalonia;
using Avalonia.Controls;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class SourceAndLogoutWindowTests
{
    [AvaloniaFact]
    public async Task SettingsShowDaemonProvidedConfigHomePidAndExactInstalledCliPath()
    {
        var cliPath = Path.GetFullPath(Path.Combine("test-installed", OperatingSystem.IsWindows() ? "qalum.exe" : "qalum"));
        await using var workspace = new TestWorkspace { InstalledCli = cliPath };
        workspace.Api.ConfigHome = Path.GetFullPath(Path.Combine(workspace.DirectoryPath, "daemon-authoritative-home"));
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.Equal(workspace.Api.ConfigHome, vm.ConfigHome);
        Assert.Equal(100, vm.DaemonPid);
        Assert.Equal(cliPath, vm.CliPath);
        vm.Navigate("settings");
        var window = new MainWindow(vm) { Width = 980, Height = 740 };
        try
        {
            window.Show(); Dispatcher.UIThread.RunJobs();
            var values = window.GetVisualDescendants().OfType<SelectableTextBlock>().Select(x => x.Text).ToArray();
            Assert.Contains(workspace.Api.ConfigHome, values);
            Assert.Contains(cliPath, values);
            Assert.Contains(window.GetVisualDescendants().OfType<TextBlock>(), x => (x.Text ?? "").Contains("--global"));
            vm.Navigate("connections"); Dispatcher.UIThread.RunJobs();
            Assert.Contains("--global", vm.ConnectionsSource);
            Assert.Contains(window.GetVisualDescendants().OfType<TextBlock>(), x => x.Text == vm.ConnectionsSource && x.IsVisible);
        }
        finally { window.Close(); }
    }

    [AvaloniaFact]
    public async Task OlderDaemonWithoutSourceMetadataShowsRestartAdviceInsteadOfGuessingProfile()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.ConfigHome = null;
        await workspace.ViewModel.AttachAsync("fake-endpoint");
        Assert.Contains("重新啟動 daemon", workspace.ViewModel.ConfigHome);
        Assert.DoesNotContain(workspace.DirectoryPath, workspace.ViewModel.ConfigHome);
    }
}
