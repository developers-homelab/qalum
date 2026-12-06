using System.Globalization;
using System.Text.RegularExpressions;
using Avalonia.Automation;
using Avalonia.Controls;
using Avalonia.Controls.Documents;
using Avalonia.Headless.XUnit;
using Avalonia.Threading;
using Avalonia.VisualTree;
using Qalum.Api;
using Qalum.Desktop.Localization;
using Qalum.Desktop.Services;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

/// <summary>
/// Desktop speaks the CLI's and the console's languages (en, zh-TW, ja; CN-076). The catalogues hold the same keys
/// with the same arguments, every key the code uses exists, and the code words nothing itself. Switching the language
/// changes every text at once, including messages already shown; the choice is Desktop's own preference.
/// </summary>
[Collection(LanguageCollection.Name)]
public sealed class LanguageTests
{
    private static readonly Regex Placeholder = new(@"\{(\d+)\}", RegexOptions.CultureInvariant);

    [Fact]
    public void EveryCatalogueHasTheSameKeysAndTheSameArguments()
    {
        var english = Text.Catalogue(Languages.English);
        Assert.NotEmpty(english);
        foreach (var language in Languages.All)
        {
            var catalogue = Text.Catalogue(language);
            Assert.Equal(english.Keys.Order(StringComparer.Ordinal), catalogue.Keys.Order(StringComparer.Ordinal));
            foreach (var (key, text) in catalogue)
            {
                Assert.False(string.IsNullOrWhiteSpace(text), $"{language} {key} is empty");
                Assert.Equal(Arguments(english[key]), Arguments(text));
            }
        }
    }

    [Fact]
    public void EveryKeyTheCodeUsesIsInTheCatalogue()
    {
        var english = Text.Catalogue(Languages.English);
        var used = new SortedSet<string>(StringComparer.Ordinal);
        foreach (var file in SourceFiles("*.axaml"))
            foreach (Match match in Regex.Matches(File.ReadAllText(file), @"\{l:T ([\w.]+)\}")) used.Add(match.Groups[1].Value);
        foreach (var file in SourceFiles("*.cs"))
        {
            var text = File.ReadAllText(file);
            foreach (Match match in Regex.Matches(text, @"\bT\(""([\w.]+)""")) used.Add(match.Groups[1].Value);
            // Messages: new("key", …) and new Message("key", …); a key always has a dot.
            foreach (Match match in Regex.Matches(text, @"new(?: Message)?\(""([a-zA-Z]+\.[\w.]+)""")) used.Add(match.Groups[1].Value);
            foreach (Match match in Regex.Matches(text, @"""([a-zA-Z]+\.[\w.]+)"" : ""([a-zA-Z]+\.[\w.]+)""")) { used.Add(match.Groups[1].Value); used.Add(match.Groups[2].Value); }
        }
        Assert.True(used.Count > 200, $"only {used.Count} keys found: the scan is broken");
        Assert.DoesNotContain(used, key => !english.ContainsKey(key));
    }

    /// <summary>A tripwire: interface text lives in the catalogues. Comments and the two names that must not change are exempt.</summary>
    [Fact]
    public void TheCodeWordsNoTextOutsideTheCatalogues()
    {
        var allowed = new[] { "繁體中文", "日本語", "開啟 Qalum Desktop", "Qalum Desktop を開く" };
        var cjk = new Regex(@"[぀-ヿ㐀-鿿＀-￯]", RegexOptions.CultureInvariant);
        var offenders = new List<string>();
        foreach (var file in SourceFiles("*.cs").Concat(SourceFiles("*.axaml")))
        {
            var lines = File.ReadAllLines(file);
            for (var i = 0; i < lines.Length; i++)
            {
                var line = lines[i].Trim();
                if (line.StartsWith("//") || line.StartsWith("<!--") || line.StartsWith("*")) continue;
                var code = line.Contains("//") && !line.Contains("://") ? line[..line.IndexOf("//", StringComparison.Ordinal)] : line;
                foreach (var name in allowed) code = code.Replace(name, "");
                if (cjk.IsMatch(code)) offenders.Add($"{Path.GetFileName(file)}:{i + 1}: {line}");
            }
        }
        Assert.Empty(offenders);
    }

    [Theory]
    [InlineData(null, "zh-TW", "zh-TW")]
    [InlineData(null, "zh-CN", "zh-TW")]
    [InlineData(null, "zh-Hant-HK", "zh-TW")]
    [InlineData(null, "ja-JP", "ja")]
    [InlineData(null, "en-GB", "en")]
    [InlineData(null, "fr-FR", "en")]
    [InlineData(null, "", "en")]
    [InlineData("ja", "zh-TW", "ja")]
    [InlineData("en", "ja-JP", "en")]
    [InlineData("fr", "ja-JP", "ja")]
    public void TheSavedChoiceWinsThenTheSystemLanguageThenEnglish(string? saved, string system, string expected) =>
        Assert.Equal(expected, Languages.Resolve(saved, CultureInfo.GetCultureInfo(system)));

    [Fact]
    public void TheChoiceIsSavedInDesktopsOwnPreferencesAndAnUnknownOneIsDropped()
    {
        var directory = Path.Combine(Path.GetTempPath(), "qalum-desktop-language-" + Guid.NewGuid().ToString("N"));
        try
        {
            var store = new SettingsStore(directory);
            store.Save(new DesktopSettings(Language: "ja"));
            Assert.Equal("ja", new SettingsStore(directory).Load().Language);
            store.Save(new DesktopSettings(Language: "fr"));
            Assert.Null(new SettingsStore(directory).Load().Language);
        }
        finally { if (Directory.Exists(directory)) Directory.Delete(directory, recursive: true); }
    }

    [AvaloniaFact]
    public async Task ThePickerSwitchesEveryPageAtOnceAndLeavesNoOtherLanguageBehind()
    {
        await using var workspace = Populated();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        await vm.ConnectAsync(vm.Connections.Single(c => c.Name == "web"));
        Assert.Equal("已連線：web", vm.Notice);
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            foreach (var language in new[] { Languages.English, Languages.Japanese, Languages.TraditionalChinese })
            {
                var picker = window.FindControl<ComboBox>("LanguagePicker")!;
                picker.SelectedItem = vm.Languages.Single(l => l.Tag == language);
                Dispatcher.UIThread.RunJobs();
                Assert.Equal(language, Text.Current.Language);
                Assert.Equal(Text.Lookup(language, "notice.connected").Replace("{0}", "web"), vm.Notice);
                foreach (var page in new[] { "tunnels", "connections", "folders", "stacks", "remote", "servers", "settings" })
                {
                    vm.Navigate(page);
                    Dispatcher.UIThread.RunJobs();
                    var texts = VisibleTexts(window);
                    Assert.Contains(Text.Lookup(language, "nav." + page), texts);
                    var leftovers = texts.Where(t => ForeignFragments(language).Any(t.Contains)).ToList();
                    Assert.True(leftovers.Count == 0, $"{language} {page}: {string.Join(" | ", leftovers)}");
                }
            }
            Assert.Equal("zh-TW", workspace.Store.Load().Language);
        }
        finally
        {
            window.Close();
            Text.Current.Use(Languages.TraditionalChinese);
        }
    }

    [AvaloniaFact]
    public async Task TheOfflineBlockAndTheAccessibleNamesFollowTheLanguage()
    {
        await using var workspace = new TestWorkspace();
        workspace.Api.NegotiateError = new HttpRequestException("no daemon", new IOException("no such pipe"));
        var vm = workspace.ViewModel;
        await vm.StartAsync();
        var window = new MainWindow(vm) { Width = 1220, Height = 1000 };
        try
        {
            window.Show();
            vm.SelectedLanguage = vm.Languages.Single(l => l.Tag == Languages.Japanese);
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("デーモンが動いていません", window.FindControl<TextBlock>("DaemonOfflineTitle")!.Text);
            Assert.Equal("3 秒ごとに自動で再試行します。", window.FindControl<TextBlock>("DaemonRetryText")!.Text);
            Assert.Contains("qalum daemon start", window.FindControl<TextBlock>("DaemonHelpText")!.Text);
            Assert.Equal("オフライン", vm.Summary);
            Assert.Equal("すべて停止", AutomationProperties.GetName(window.FindControl<Button>("DisconnectAllButton")!));
            Assert.Equal("トンネルを検索", AutomationProperties.GetName(window.FindControl<TextBox>("TunnelSearch")!));
        }
        finally
        {
            window.Close();
            Text.Current.Use(Languages.TraditionalChinese);
        }
    }

    [AvaloniaFact]
    public async Task TheDaemonIsAskedForTheCurrentLanguage()
    {
        await using var workspace = Populated();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        try
        {
            Text.Current.Use(Languages.Japanese);
            vm.SelectedTunnel = vm.VisibleTunnels.First();
            await vm.OpenInspectorAsync();
            vm.ShowLogin(vm.Servers.Single(s => s.Name == "work"));
            _ = vm.BeginLoginAsync();
            await workspace.Api.LoginStarted.Task.WaitAsync(TimeSpan.FromSeconds(5));
            Assert.Equal(["ja"], workspace.Api.InspectorLanguages);
            Assert.Equal("ja", workspace.Api.LoginRequest!.Lang);
            Assert.Equal("work にログイン", vm.LoginTitle);
            await vm.CancelLoginAsync();
        }
        finally { Text.Current.Use(Languages.TraditionalChinese); }
    }

    [AvaloniaFact]
    public async Task AnOpenEditorKeepsItsChoicesWhileItsTextsChange()
    {
        await using var workspace = Populated();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.NewConnectionCommand.Execute(null);
        var editor = vm.ConnectionEditor!;
        editor.ProtocolIndex = 1; editor.RestartIndex = 2;
        Assert.Null(editor.ToRequest());
        Assert.Equal("請輸入連線名稱。", editor.Status);
        var window = new ConnectionEditorWindow(vm);
        try
        {
            window.Show();
            Text.Current.Use(Languages.English);
            Dispatcher.UIThread.RunJobs();
            Assert.Equal("Enter the connection's name.", editor.Status);
            Assert.Equal("Add connection", editor.Title);
            Assert.Equal((1, 2), (editor.ProtocolIndex, editor.RestartIndex));
            var protocol = window.FindControl<ComboBox>("ProtocolInput")!;
            Assert.Equal(1, protocol.SelectedIndex);
            Assert.Equal("https (TLS)", Assert.IsType<OptionLabel>(protocol.SelectedItem).Label);
            Assert.Contains("https (TLS)", VisibleTexts(window));
            Assert.Equal("Save", window.FindControl<Button>("SaveButton")!.Content);
        }
        finally
        {
            window.Close();
            Text.Current.Use(Languages.TraditionalChinese);
        }
    }

    private static TestWorkspace Populated()
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers = [new ServerInfo { Name = "work", Host = "https://work.example.com", Current = true, DeviceKey = "approved" }];
        workspace.Api.Credentials = [new CredentialInfo { Server = "work", Host = "https://work.example.com", State = "approved", Stored = true, Kind = "device_key", KeyId = "dk_1" }];
        workspace.Api.Connections = [new Connection { Name = "web", ServiceHost = "127.0.0.1", ServicePort = 3000, ServiceProtocol = "http", App = "web" }];
        workspace.Api.Tunnels = [new TunnelInfo { Name = "api", Server = "work", State = "reconnecting", Attempt = 2, NextInMs = 1500, Reason = "dial tcp: refused" }];
        workspace.Api.RemoteStatuses = [new RemoteStatus { Server = "work", Paired = true, Enabled = true, State = "retrying", LastError = "the server refused the Remote channel (403 forbidden): no", ManageConnections = false }];
        workspace.Api.RemotePermissions["work"] = [new RemoteConnectionPermission { Name = "web", ServicePort = 3000, Allowed = true, Available = true }];
        return workspace;
    }

    private static IReadOnlyList<int> Arguments(string text) =>
        Placeholder.Matches(text).Select(m => int.Parse(m.Groups[1].Value, CultureInfo.InvariantCulture)).Distinct().Order().ToArray();

    /// <summary>Pieces of the other catalogues' texts that this language never uses: one of them on screen is a text left behind.</summary>
    private static IReadOnlyList<string> ForeignFragments(string language)
    {
        var own = Text.Catalogue(language).Values.ToArray();
        return Languages.All.Where(other => other != language)
            .SelectMany(other => Text.Catalogue(other).Values)
            .SelectMany(text => Placeholder.Split(text).Where((_, index) => index % 2 == 0))
            .Select(fragment => fragment.Trim(' ', '·', '：', ':', '/', '（', '）', '(', ')', '↗', '＋', '◐', '…', '.', '。', ','))
            .Where(fragment => fragment.Length >= 3 && !own.Any(text => text.Contains(fragment, StringComparison.Ordinal)))
            .Distinct().ToArray();
    }

    private static List<string> VisibleTexts(Window window) =>
        window.GetVisualDescendants().OfType<TextBlock>().Where(t => t.IsEffectivelyVisible)
            .Select(t => t.Text is { Length: > 0 } text ? text : string.Concat(t.Inlines?.OfType<Run>().Select(r => r.Text) ?? []))
            .Concat(window.GetVisualDescendants().OfType<Control>().Where(c => c.IsEffectivelyVisible).Select(AutomationProperties.GetName).OfType<string>())
            .Where(t => t.Length > 0)
            .ToList();

    private static IEnumerable<string> SourceFiles(string pattern)
    {
        var root = Path.Combine(DesktopRoot(), "src");
        return Directory.EnumerateFiles(root, pattern, SearchOption.AllDirectories)
            .Where(f => !f.Contains($"{Path.DirectorySeparatorChar}obj{Path.DirectorySeparatorChar}") && !f.Contains($"{Path.DirectorySeparatorChar}bin{Path.DirectorySeparatorChar}"));
    }

    private static string DesktopRoot()
    {
        for (var directory = new DirectoryInfo(AppContext.BaseDirectory); directory is not null; directory = directory.Parent)
            if (File.Exists(Path.Combine(directory.FullName, "Qalum.Desktop.slnx"))) return directory.FullName;
        throw new DirectoryNotFoundException("Qalum.Desktop.slnx not found above the test output.");
    }
}
