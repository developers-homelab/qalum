using System.ComponentModel;
using Avalonia;
using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Controls.Primitives;
using Avalonia.Input;
using Avalonia.Interactivity;
using Avalonia.Input.Platform;
using Avalonia.LogicalTree;
using Avalonia.Markup.Xaml;
using Avalonia.Platform.Storage;
using Avalonia.Threading;
using Qalum.Api;
using Qalum.Desktop.Controls;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop;

public partial class MainWindow : Window
{
    private readonly MainViewModel viewModel = null!;
    private AppearanceWindow? appearanceWindow;
    private LoginWindow? loginWindow;
    private RemotePairingWindow? pairingWindow;
    private ConnectionEditorWindow? connectionEditorWindow;
    private ServerEditorWindow? serverEditorWindow;
    private string? remoteDetailsServer;

    public MainWindow() => AvaloniaXamlLoader.Load(this);

    public MainWindow(MainViewModel viewModel) : this()
    {
        this.viewModel = viewModel;
        DataContext = viewModel;
        viewModel.PropertyChanged += ViewModelChanged;
        if (this.FindControl<BurrowScene>("HeroScene") is { } heroScene)
            heroScene.PhaseChanged += phase => { if (Application.Current is { } app) AppearanceService.Apply(app, phase); };
        Closing += (_, e) =>
        {
            if (Application.Current is App { AllowWindowClose: false, TrayAvailable: true } && viewModel.CloseToTray)
            { e.Cancel = true; Hide(); }
        };
        Closed += (_, _) => viewModel.PropertyChanged -= ViewModelChanged;
    }

    private void ViewModelChanged(object? sender, PropertyChangedEventArgs e)
    {
        if (e.PropertyName == nameof(MainViewModel.PairingOpen))
        {
            if (viewModel.PairingOpen && pairingWindow is null)
            {
                pairingWindow = new RemotePairingWindow(viewModel);
                pairingWindow.Closed += (_, _) => { pairingWindow = null; viewModel.CancelPairing(); };
                _ = pairingWindow.ShowDialog(this);
            }
            else if (!viewModel.PairingOpen) pairingWindow?.Close();
        }
        if (e.PropertyName == nameof(MainViewModel.ConnectionEditor))
        {
            if (viewModel.ConnectionEditor is not null && connectionEditorWindow is null)
            {
                connectionEditorWindow = new ConnectionEditorWindow(viewModel);
                connectionEditorWindow.Closed += (_, _) => { connectionEditorWindow = null; viewModel.CancelConnectionEditCommand.Execute(null); };
                _ = connectionEditorWindow.ShowDialog(this);
            }
            else if (viewModel.ConnectionEditor is null) connectionEditorWindow?.Close();
        }
        if (e.PropertyName == nameof(MainViewModel.ServerEditor))
        {
            if (viewModel.ServerEditor is not null && serverEditorWindow is null)
            {
                serverEditorWindow = new ServerEditorWindow(viewModel);
                serverEditorWindow.Closed += (_, _) => { serverEditorWindow = null; viewModel.CancelServerEditCommand.Execute(null); };
                _ = serverEditorWindow.ShowDialog(this);
            }
            else if (viewModel.ServerEditor is null) serverEditorWindow?.Close();
        }
        // Another server's Remote details start at the top; the polling refresh of the same server keeps the place.
        if (e.PropertyName == nameof(MainViewModel.SelectedRemote) && viewModel.SelectedRemote?.Server != remoteDetailsServer)
        {
            remoteDetailsServer = viewModel.SelectedRemote?.Server;
            this.FindControl<ScrollViewer>("RemoteDetailsScroll")?.ScrollToHome();
        }
        if (e.PropertyName == nameof(MainViewModel.Logs) && viewModel.FollowLogs)
            Dispatcher.UIThread.Post(() => this.FindControl<ScrollViewer>("LogsScroll")?.ScrollToEnd());
        if (e.PropertyName == nameof(MainViewModel.LoginOpen))
        {
            if (viewModel.LoginOpen && loginWindow is null)
            {
                loginWindow = new LoginWindow(viewModel);
                loginWindow.Closed += async (_, _) =>
                {
                    loginWindow = null;
                    await viewModel.CancelLoginAsync();
                };
                _ = loginWindow.ShowDialog(this);
            }
            else if (!viewModel.LoginOpen) loginWindow?.Close();
        }
    }

    private async void OpenAppearance(object? sender, RoutedEventArgs e)
    {
        if (appearanceWindow != null) { appearanceWindow.Activate(); return; }
        appearanceWindow = new AppearanceWindow(viewModel);
        await appearanceWindow.ShowDialog(this);
        appearanceWindow = null;
        this.FindControl<Button>("AppearanceButton")?.Focus();
    }

    /// <summary>
    /// Opens a server row's "⋯" menu with the entries its key's state allows (<see cref="MainViewModel.ServerMenu"/>).
    /// The button opens it from the keyboard (Enter, Space) as well, and the first entry takes focus.
    /// </summary>
    private void OpenServerMenu(object? sender, RoutedEventArgs e)
    {
        if (sender is not Button { DataContext: CredentialRow row } button) return;
        var menu = new MenuFlyout { Placement = PlacementMode.BottomEdgeAlignedRight };
        foreach (var item in viewModel.ServerMenu(row))
        {
            var entry = new MenuItem { Header = item.Label, Command = item.Command, CommandParameter = item.Row };
            AutomationProperties.SetName(entry, item.Label);
            if (item.Danger) entry.Bind(TemplatedControl.ForegroundProperty, entry.GetResourceObservable("Danger"));
            menu.Items.Add(entry);
        }
        menu.Opened += (_, _) => (menu.Items.FirstOrDefault() as MenuItem)?.Focus(NavigationMethod.Directional);
        FlyoutBase.SetAttachedFlyout(button, menu);
        FlyoutBase.ShowAttachedFlyout(button);
    }

    private async void CopyPublicUrl(object? sender, RoutedEventArgs e)
    {
        if (viewModel.SelectedTunnel?.Info.Public is { Length: > 0 } url && Clipboard != null)
            await viewModel.RunOperationAsync(() => Clipboard.SetTextAsync(url));
    }
    private async void OpenPublicUrl(object? sender, RoutedEventArgs e) => await viewModel.RunOperationAsync(() => { viewModel.OpenPublicUrl(); return Task.CompletedTask; });

    /// <summary>
    /// Opens the "⋯" menu of a row of the folders or stacks table (<see cref="MainViewModel.StackMenu"/>,
    /// <see cref="MainViewModel.FolderMenu"/> and the folder's connection and server menus). An entry that does not
    /// apply is shown disabled with the reason in its tip; the first entry takes focus.
    /// </summary>
    private void OpenRowMenu(object? sender, RoutedEventArgs e)
    {
        if (sender is not Button button) return;
        IReadOnlyList<RowMenuItem> items = button.DataContext switch
        {
            StackRow stack => viewModel.StackMenu(stack),
            FolderRow folder => viewModel.FolderMenu(folder),
            FolderConnectionRow connection => viewModel.FolderConnectionMenu(connection),
            FolderServerRow server => viewModel.FolderServerMenu(server),
            _ => []
        };
        if (items.Count == 0) return;
        var menu = new MenuFlyout { Placement = PlacementMode.BottomEdgeAlignedRight };
        foreach (var item in items)
        {
            var entry = new MenuItem { Header = item.Label, Command = item.Command, CommandParameter = item.Parameter, IsEnabled = item.Enabled };
            AutomationProperties.SetName(entry, item.Label);
            if (item.Tip is { Length: > 0 } tip) { ToolTip.SetTip(entry, tip); ToolTip.SetShowOnDisabled(entry, true); }
            if (item.Danger) entry.Bind(TemplatedControl.ForegroundProperty, entry.GetResourceObservable("Danger"));
            menu.Items.Add(entry);
        }
        menu.Opened += (_, _) => menu.Items.OfType<MenuItem>().FirstOrDefault(i => i.IsEnabled)?.Focus(NavigationMethod.Directional);
        FlyoutBase.SetAttachedFlyout(button, menu);
        FlyoutBase.ShowAttachedFlyout(button);
    }

    /// <summary>"以勾選的 profile 開啟" in a stack's "▾": closes the profile list, then ups the stack with the checked ones.</summary>
    private void UpWithProfiles(object? sender, RoutedEventArgs e)
    {
        if (sender is not Control { DataContext: StackRow row } control) return;
        control.FindLogicalAncestorOfType<Popup>()?.Close();
        viewModel.UpStackCommand.Execute(row);
    }

    /// <summary>Puts text on the clipboard, for "複製路徑".</summary>
    public async Task CopyTextAsync(string text)
    {
        if (Clipboard != null) await Clipboard.SetTextAsync(text);
    }

    /// <summary>The folder picker for "加入資料夾": one directory, as a local path.</summary>
    public async Task<string?> PickFolderAsync()
    {
        var picked = await StorageProvider.OpenFolderPickerAsync(new FolderPickerOpenOptions { Title = Localization.Text.T("folders.pickTitle"), AllowMultiple = false });
        return picked.Count == 1 ? picked[0].TryGetLocalPath() : null;
    }

    /// <summary>The file picker for a stack's "加入": a compose file (any name, `qalum-compose.yaml` first).</summary>
    public async Task<string?> PickStackFileAsync()
    {
        var picked = await StorageProvider.OpenFilePickerAsync(new FilePickerOpenOptions
        {
            Title = Localization.Text.T("stacks.pickTitle"), AllowMultiple = false,
            FileTypeFilter = [new FilePickerFileType("qalum-compose.yaml") { Patterns = ["qalum-compose.yaml"] }, new FilePickerFileType("YAML") { Patterns = ["*.yaml", "*.yml"] }]
        });
        return picked.Count == 1 ? picked[0].TryGetLocalPath() : null;
    }

    /// <summary>
    /// The choice among automatic-port candidates (CD-095): each with its port, address, PID, process and working
    /// directory. Nothing is chosen for the user: cancelling opens nothing.
    /// </summary>
    public async Task<AutoCandidate?> ChooseCandidateAsync(string what, IReadOnlyList<AutoCandidate> candidates)
    {
        Show(); Activate();
        var dialog = new Window { Title = Localization.Text.T("candidates.title"), Width = 620, SizeToContent = SizeToContent.Height, CanResize = false, WindowStartupLocation = WindowStartupLocation.CenterOwner };
        var list = new ListBox { ItemsSource = candidates.Select(c => new CandidateChoice(c)).ToArray(), MaxHeight = 320, SelectedIndex = 0 };
        list.ItemTemplate = new Avalonia.Controls.Templates.FuncDataTemplate<CandidateChoice>((choice, _) => new TextBlock { Text = choice?.Text, TextWrapping = Avalonia.Media.TextWrapping.Wrap });
        AutomationProperties.SetName(list, Localization.Text.T("candidates.list"));
        var cancel = new Button { Content = Localization.Text.T("common.cancel"), IsCancel = true };
        var choose = new Button { Content = Localization.Text.T("candidates.use") }; choose.Classes.Add("primary");
        cancel.Click += (_, _) => dialog.Close(null);
        choose.Click += (_, _) => dialog.Close((list.SelectedItem as CandidateChoice)?.Candidate);
        dialog.Content = new StackPanel
        {
            Margin = new Thickness(24), Spacing = 14,
            Children =
            {
                new TextBlock { Text = what, TextWrapping = Avalonia.Media.TextWrapping.Wrap, FontWeight = Avalonia.Media.FontWeight.SemiBold },
                new TextBlock { Text = Localization.Text.T("candidates.help"), TextWrapping = Avalonia.Media.TextWrapping.Wrap },
                list,
                new StackPanel { Orientation = Avalonia.Layout.Orientation.Horizontal, HorizontalAlignment = Avalonia.Layout.HorizontalAlignment.Right, Spacing = 10, Children = { cancel, choose } }
            }
        };
        dialog.Opened += (_, _) => list.Focus();
        return await dialog.ShowDialog<AutoCandidate?>(this);
    }

    private sealed class CandidateChoice(AutoCandidate candidate)
    {
        public AutoCandidate Candidate { get; } = candidate;
        public string Text => Localization.Text.T("candidates.row", Candidate.Port, string.IsNullOrEmpty(Candidate.Host) ? "—" : Candidate.Host, Candidate.Pid,
            string.IsNullOrEmpty(Candidate.Process) ? "—" : Candidate.Process, string.IsNullOrEmpty(Candidate.Cwd) ? "—" : Candidate.Cwd);
    }

    public async Task<bool> ConfirmAsync(string message)
    {
        Show(); Activate();
        var dialog = new Window { Title = Localization.Text.T("confirm.title"), Width = 480, SizeToContent = SizeToContent.Height, CanResize = false, WindowStartupLocation = WindowStartupLocation.CenterOwner };
        var cancel = new Button { Content = Localization.Text.T("common.cancel"), IsCancel = true };
        var confirm = new Button { Content = Localization.Text.T("confirm.continue") }; confirm.Classes.Add("primary");
        cancel.Click += (_, _) => dialog.Close(false);
        confirm.Click += (_, _) => dialog.Close(true);
        dialog.Content = new StackPanel
        {
            Margin = new Thickness(24), Spacing = 20,
            Children = { new TextBlock { Text = message, TextWrapping = Avalonia.Media.TextWrapping.Wrap }, new StackPanel { Orientation = Avalonia.Layout.Orientation.Horizontal, HorizontalAlignment = Avalonia.Layout.HorizontalAlignment.Right, Spacing = 10, Children = { cancel, confirm } } }
        };
        dialog.Opened += (_, _) => cancel.Focus();
        return await dialog.ShowDialog<bool>(this);
    }
}
