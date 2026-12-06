using Avalonia.Controls;
using Avalonia.Markup.Xaml;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop;
public partial class LoginWindow : Window
{
    public LoginWindow() => AvaloniaXamlLoader.Load(this);
    public LoginWindow(MainViewModel vm) : this()
    {
        DataContext = vm;
        Opened += (_, _) => { if (!vm.LoginRunning) this.FindControl<Button>("BeginLoginButton")?.Focus(); };
    }
}
