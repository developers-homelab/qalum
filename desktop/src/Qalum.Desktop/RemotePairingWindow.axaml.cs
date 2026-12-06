using Avalonia.Controls;
using Avalonia.Markup.Xaml;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop;
public partial class RemotePairingWindow : Window
{
    public RemotePairingWindow() => AvaloniaXamlLoader.Load(this);
    public RemotePairingWindow(MainViewModel vm) : this() => DataContext = vm;
}
