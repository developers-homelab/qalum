using System.Globalization;
using Avalonia;
using Avalonia.Controls;
using Avalonia.Controls.ApplicationLifetimes;
using Avalonia.Markup.Xaml;
using Avalonia.Platform;
using Avalonia.Threading;
using Qalum.Api;
using Qalum.Desktop.Localization;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using static Qalum.Desktop.Localization.Text;

namespace Qalum.Desktop;

public partial class App : Application
{
    private MainViewModel? viewModel;
    private MainWindow? window;
    private TrayIcon? tray;
    private bool exiting;
    private bool showRequested;
    public bool AllowWindowClose => exiting;
    public bool TrayAvailable => tray?.NativeMenuExporter != null;

    public override void Initialize()
    {
        AvaloniaXamlLoader.Load(this);
        AppearanceService.Apply(this, "day");
    }

    public override void OnFrameworkInitializationCompleted()
    {
        if (ApplicationLifetime is IClassicDesktopStyleApplicationLifetime desktop)
        {
            desktop.ShutdownMode = ShutdownMode.OnExplicitShutdown;
            // The language comes first: Desktop's own choice, or the system's display language (as the console does).
            var store = new SettingsStore();
            Text.Current.Use(Languages.Resolve(store.Load().Language, CultureInfo.CurrentUICulture));
            viewModel = new MainViewModel(new PlatformServices(), store);
            viewModel.AppearanceChanged += () => AppearanceService.Apply(this, viewModel.ResolvedPhase);
            AppearanceService.Apply(this, viewModel.ResolvedPhase);
            window = new MainWindow(viewModel);
            viewModel.ConfirmAsync = window.ConfirmAsync;
            viewModel.PickFolderAsync = window.PickFolderAsync;
            viewModel.PickStackFileAsync = window.PickStackFileAsync;
            viewModel.CopyTextAsync = window.CopyTextAsync;
            viewModel.ChooseCandidateAsync = window.ChooseCandidateAsync;
            desktop.MainWindow = window;
            tray = new TrayIcon
            {
                Icon = new WindowIcon(AssetLoader.Open(new Uri("avares://Qalum.Desktop/Assets/qalum.ico"))),
                ToolTipText = "Qalum Desktop", IsVisible = true,
                Command = new ActionCommand(_ => ShowMainWindow())
            };
            TrayIcon.SetIcons(this, new TrayIcons { tray });
            viewModel.StateChanged += UpdateTray;
            UpdateTray();
            var startupHandled = false;
            window.Opened += async (_, _) =>
            {
                if (startupHandled) return;
                startupHandled = true;
                if ((desktop.Args?.Contains("--minimized") == true || viewModel.StartMinimized) && TrayAvailable && !Volatile.Read(ref showRequested)) window.Hide();
                await viewModel.StartAsync();
            };
            // V10: a later start of Desktop asks this one for its window instead of opening another.
            Program.Instance?.OnShow(() =>
            {
                Volatile.Write(ref showRequested, true);
                Dispatcher.UIThread.Post(ShowMainWindow);
            });
            window.Closed += (_, _) => { if (!exiting) _ = ExitAsync(); };
            desktop.ShutdownRequested += (_, e) =>
            {
                if (exiting) return;
                e.Cancel = true;
                _ = ExitAsync();
            };
            desktop.Exit += (_, _) => tray.Dispose();
        }
        base.OnFrameworkInitializationCompleted();
    }

    /// <summary>Shows the main window, restores it and brings it to the front, also when it is hidden in the tray.</summary>
    public void ShowMainWindow()
    {
        if (window is null || exiting) return;
        window.Show();
        if (window.WindowState == WindowState.Minimized) window.WindowState = WindowState.Normal;
        window.Activate();
    }

    private void UpdateTray()
    {
        if (tray is null || viewModel is null) return;
        tray.ToolTipText = $"Qalum · {viewModel.DaemonState}";
        var menu = new NativeMenu();
        menu.Items.Add(new NativeMenuItem(viewModel.DaemonState) { IsEnabled = false });
        menu.Items.Add(new NativeMenuItem(T("tray.open")) { Command = new ActionCommand(_ => ShowMainWindow()) });
        menu.Items.Add(new NativeMenuItemSeparator());
        var connectMenu = new NativeMenu();
        foreach (var connection in viewModel.Connections)
            connectMenu.Items.Add(new NativeMenuItem(connection.Name) { Command = viewModel.QuickConnectCommand, CommandParameter = connection, IsEnabled = viewModel.CanOperate });
        menu.Items.Add(new NativeMenuItem(T("tray.quickConnect")) { Menu = connectMenu, IsEnabled = connectMenu.Items.Count > 0 && viewModel.Online });
        var disconnectMenu = new NativeMenu();
        foreach (var tunnel in viewModel.AllTunnels.Where(t => t.CanDisconnect))
            disconnectMenu.Items.Add(new NativeMenuItem(tunnel.Name) { Command = viewModel.DisconnectCommand, CommandParameter = tunnel });
        menu.Items.Add(new NativeMenuItem(T("tray.disconnect")) { Menu = disconnectMenu, IsEnabled = disconnectMenu.Items.Count > 0 });
        menu.Items.Add(new NativeMenuItemSeparator());
        // Starting asks the operating system to run the daemon's boot entry (DT-070), never the CLI; stopping is a
        // daemon API call with a confirmation.
        menu.Items.Add(new NativeMenuItem(T("tray.startDaemon")) { Command = viewModel.StartDaemonCommand, IsEnabled = viewModel.CanStartDaemon });
        menu.Items.Add(new NativeMenuItem(T("tray.stopDaemon")) { Command = new ActionCommand(_ => { ShowMainWindow(); viewModel.StopCommand.Execute(null); }), IsEnabled = viewModel.Online });
        menu.Items.Add(new NativeMenuItem(T("tray.quit")) { Command = new ActionCommand(_ => _ = ExitAsync()) });
        tray.Menu = menu;
    }

    public async Task ExitAsync()
    {
        if (exiting) return;
        exiting = true;
        // A start from now on waits for the lock (released when this process ends) instead of being told "ok".
        Program.Instance?.StopListening();
        // Closing API subscriptions restores the idle countdown. Never call
        // /shutdown here: CLI-opened tunnels belong to the shared daemon.
        if (viewModel != null) await viewModel.DisposeAsync();
        tray?.Dispose();
        (ApplicationLifetime as IClassicDesktopStyleApplicationLifetime)?.Shutdown();
    }
}
