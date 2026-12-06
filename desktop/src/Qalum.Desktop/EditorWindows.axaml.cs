using Avalonia.Controls;
using Avalonia.Markup.Xaml;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop;

public partial class ConnectionEditorWindow : Window
{
    public ConnectionEditorWindow() => AvaloniaXamlLoader.Load(this);
    public ConnectionEditorWindow(MainViewModel vm) : this()
    {
        DataContext = vm;
        Opened += (_, _) => this.FindControl<TextBox>(vm.ConnectionEditor?.IsNew == false ? "PortInput" : "NameInput")?.Focus();
    }
}

public partial class ServerEditorWindow : Window
{
    public ServerEditorWindow() => AvaloniaXamlLoader.Load(this);
    public ServerEditorWindow(MainViewModel vm) : this()
    {
        DataContext = vm;
        Opened += (_, _) => this.FindControl<TextBox>(vm.ServerEditor?.IsNew == false ? "HostInput" : "NameInput")?.Focus();
    }
}
