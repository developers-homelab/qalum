using Avalonia;
using Avalonia.Headless;
using Avalonia.Headless.XUnit;

[assembly: AvaloniaTestApplication(typeof(Qalum.Desktop.Tests.TestAppBuilder))]

namespace Qalum.Desktop.Tests;

public static class TestAppBuilder
{
    public static AppBuilder BuildAvaloniaApp() => AppBuilder.Configure<App>()
        .UseHeadless(new AvaloniaHeadlessPlatformOptions());

    /// <summary>
    /// The tests read zh-TW texts, whatever the machine's display language (App picks it only for a real
    /// desktop lifetime). Tests that switch the language run alone (<see cref="LanguageCollection"/>) and switch back.
    /// </summary>
    [System.Runtime.CompilerServices.ModuleInitializer]
    internal static void PinTheLanguage() => Localization.Text.Current.Use(Localization.Languages.TraditionalChinese);
}

/// <summary>Tests that change the process-wide language: they never run alongside the others.</summary>
[Xunit.CollectionDefinition(Name, DisableParallelization = true)]
public sealed class LanguageCollection
{
    public const string Name = "Language";
}
