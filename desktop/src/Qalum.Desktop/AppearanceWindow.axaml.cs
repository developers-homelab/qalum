using Avalonia.Controls;
using Avalonia.Input;
using Avalonia.Interactivity;
using Avalonia.Markup.Xaml;
using Qalum.Desktop.ViewModels;

namespace Qalum.Desktop;
public partial class AppearanceWindow : Window
{
    public AppearanceWindow() => AvaloniaXamlLoader.Load(this);
    public AppearanceWindow(MainViewModel vm) : this()
    {
        DataContext = vm;
        Opened += (_, _) => this.FindControl<ComboBox>("DaylightPicker")?.Focus();
        KeyDown += (_, e) => { if (e.Key == Key.Escape) { e.Handled = true; Close(); } };
    }
    private void Done(object? sender, RoutedEventArgs e) => Close();
}
