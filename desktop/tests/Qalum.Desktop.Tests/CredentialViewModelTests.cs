using Avalonia.Headless.XUnit;
using Qalum.Api;
using Qalum.Desktop.ViewModels;
using Xunit;

namespace Qalum.Desktop.Tests;

public sealed class CredentialViewModelTests
{
    [AvaloniaFact]
    public async Task LogoutRequiresConfirmationAndOnlyChangesSelectedServer()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        Assert.Equal(2, vm.Credentials.Count);
        Assert.Equal("Alice", vm.Credentials.Single(x => x.Server == "work").Account);
        var selected = vm.Credentials.Single(x => x.Server == "work");
        await vm.LogoutAsync(selected);
        Assert.Empty(workspace.Api.Logouts);
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.LogoutAsync(selected);
        Assert.Equal("work", Assert.Single(workspace.Api.Logouts));
        Assert.False(vm.Credentials.Single(x => x.Server == "work").Stored);
        Assert.True(vm.Credentials.Single(x => x.Server == "personal").Stored);
        Assert.Contains("已在伺服器撤銷", vm.Notice);
        Assert.Equal(0, workspace.Api.ShutdownCount);
        Assert.True(vm.Online);
    }

    [AvaloniaFact]
    public async Task LogoutWarningExplainsServerRevocationCouldNotBeConfirmed()
    {
        await using var workspace = CreateWorkspace();
        workspace.Api.LogoutResult = new CredentialLogoutResult { Server = "work", Removed = true, Revoked = false, ServerClear = false, Warning = "server unavailable" };
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ConfirmAsync = _ => Task.FromResult(true);
        await vm.LogoutAsync(vm.Credentials.Single(x => x.Server == "work"));
        Assert.False(vm.Credentials.Single(x => x.Server == "work").Stored);
        Assert.Contains("無法確認", vm.Notice);
        Assert.Contains("Console", vm.Notice);
        Assert.DoesNotContain("已在伺服器撤銷", vm.Notice);
    }

    [AvaloniaFact]
    public async Task ChangeAccountStartsNewDaemonKeyFlowAndNormalLoginResetsTheChoice()
    {
        await using var workspace = CreateWorkspace();
        var vm = workspace.ViewModel;
        await vm.AttachAsync("fake-endpoint");
        vm.ChangeIdentityCommand.Execute(vm.Credentials.Single(x => x.Server == "work"));
        Assert.True(vm.LoginOpen);
        Assert.True(vm.LoginNewKey);
        Assert.Equal("work", vm.LoginServer);
        workspace.Api.LoginMessages.Writer.TryWrite(new LoginEvent { Type = "error", Error = "cancelled for test" });
        workspace.Api.LoginMessages.Writer.Complete();
        await vm.BeginLoginAsync();
        Assert.True(workspace.Api.LoginRequest!.NewKey);
        Assert.Equal("work", workspace.Api.LoginRequest.Server);
        vm.ShowLogin(new ServerInfo { Name = "personal" });
        Assert.False(vm.LoginNewKey);
        Assert.Equal("personal", vm.LoginServer);
    }

    [Fact]
    public void InvalidAndPendingCredentialRowsShowStateAndPublicDetails()
    {
        var invalid = new CredentialRow(new CredentialInfo { Server = "work", State = "invalid", Stored = true, Problem = "malformed key", Fingerprint = "SHA256:public" });
        Assert.True(invalid.HasProblem);
        Assert.Equal("malformed key", invalid.Problem);
        Assert.Equal("SHA256:public", invalid.Fingerprint);
        Assert.Equal("金鑰無法使用", invalid.StateLabel);
        Assert.Equal("等待核准", new CredentialRow(new CredentialInfo { State = "pending" }).StateLabel);
        Assert.Equal("尚未登入", new CredentialRow(new CredentialInfo { State = "none" }).StateLabel);
    }

    private static TestWorkspace CreateWorkspace()
    {
        var workspace = new TestWorkspace();
        workspace.Api.Servers =
        [
            new() { Name = "work", Host = "https://work.example.com", DeviceKey = "approved", Current = true },
            new() { Name = "personal", Host = "https://personal.example.com", DeviceKey = "approved" }
        ];
        workspace.Api.Credentials =
        [
            new() { Server = "work", Host = "https://work.example.com", Stored = true, State = "approved", Kind = "device_key", KeyId = "key_work", Account = new Account { Id = "account-1", DisplayName = "Alice" } },
            new() { Server = "personal", Host = "https://personal.example.com", Stored = true, State = "approved", Kind = "device_key", KeyId = "key_personal" }
        ];
        return workspace;
    }
}
