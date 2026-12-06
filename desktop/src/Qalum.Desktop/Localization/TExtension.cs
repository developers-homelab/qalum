using Avalonia.Data;
using Avalonia.Markup.Xaml;

namespace Qalum.Desktop.Localization;

/// <summary>
/// <c>{l:T key}</c> in XAML: the key's text in the current language, updated when the language changes.
/// </summary>
public sealed class TExtension : MarkupExtension
{
    public TExtension() { }
    public TExtension(string key) => Key = key;

    public string Key { get; set; } = "";

    public override object ProvideValue(IServiceProvider serviceProvider) =>
        new ReflectionBinding(nameof(TextEntry.Value)) { Source = Text.Current.Entry(Key), Mode = BindingMode.OneWay };
}
