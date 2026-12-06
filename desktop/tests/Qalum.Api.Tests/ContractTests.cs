using System.Reflection;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using Qalum.Api;
using Xunit;
using YamlDotNet.RepresentationModel;

namespace Qalum.Api.Tests;

public sealed class ContractTests
{
    private static readonly IReadOnlyDictionary<string, Type> Aliases = new Dictionary<string, Type>
    {
        ["APIError"] = typeof(ApiError), ["WebSocket"] = typeof(WebSocketInfo),
        ["Body"] = typeof(CapturedBody), ["Event"] = typeof(ExchangeEvent),
        ["Outcome"] = typeof(string), ["Header"] = typeof(Dictionary<string, string[]>)
    };

    [Fact]
    public void EveryOpenApiExampleDeserializesWithoutDroppingFields()
    {
        var document = new YamlStream();
        document.Load(new StringReader(File.ReadAllText(Path.Combine(AppContext.BaseDirectory, "qalum-daemon.yaml"))));
        var root = (YamlMappingNode)document.Documents[0].RootNode;
        var schemas = (YamlMappingNode)((YamlMappingNode)root.Children["components"]).Children["schemas"];
        var count = 0;
        foreach (var (key, value) in schemas.Children)
        {
            var name = ((YamlScalarNode)key).Value!;
            var schema = (YamlMappingNode)value;
            Assert.True(schema.Children.TryGetValue("example", out var example), $"{name} needs an example");
            var type = Aliases.TryGetValue(name, out var alias) ? alias : typeof(DaemonClient).Assembly.GetType("Qalum.Api." + name);
            Assert.NotNull(type);
            var json = ToJson(example!, schema, schemas);
            var model = JsonSerializer.Deserialize(json.ToJsonString(), type, DaemonJson.Options);
            Assert.NotNull(model);
            var encoded = JsonSerializer.SerializeToNode(model, type, DaemonJson.Options)!;
            Compare(json, encoded, name);
            if (schema.Children.TryGetValue("properties", out var fields))
            {
                var modelFields = type.GetProperties().Select(p => p.GetCustomAttribute<JsonPropertyNameAttribute>()?.Name ?? p.Name).ToHashSet();
                foreach (var field in ((YamlMappingNode)fields).Children.Keys.Cast<YamlScalarNode>())
                    Assert.Contains(field.Value!, modelFields);
            }
            count++;
        }
        Assert.True(count >= 35, "Contract examples unexpectedly disappeared.");
    }

    /// <summary>Every daemon API 1.2 route DaemonClient calls. Desktop has no other channel to qalum (D1).</summary>
    public static readonly TheoryData<string, string> DesktopRoutes = new()
    {
        { "get", "/_ping" }, { "get", "/version" }, { "get", "/info" }, { "get", "/events" }, { "post", "/shutdown" },
        { "get", "/tunnels" }, { "delete", "/tunnels" }, { "delete", "/tunnels/{name}" }, { "get", "/tunnels/{name}/logs" },
        { "post", "/logins" }, { "post", "/logins/{id}/answer" }, { "delete", "/logins/{id}" },
        { "get", "/servers" }, { "post", "/servers" }, { "get", "/servers/{name}" }, { "patch", "/servers/{name}" }, { "delete", "/servers/{name}" },
        { "put", "/current-server" },
        { "get", "/connections" }, { "post", "/connections" }, { "get", "/connections/{name}" }, { "put", "/connections/{name}" },
        { "delete", "/connections/{name}" }, { "post", "/connections/{name}/connect" }, { "post", "/connections/{name}/rename" },
        { "get", "/credentials" }, { "delete", "/credentials/{server}" },
        { "post", "/inspector/sessions" },
        { "get", "/remote" }, { "put", "/remote/{server}" }, { "post", "/remote/{server}/pairings" },
        { "get", "/remote/{server}/connections" }, { "put", "/remote/{server}/connections/{name}" },
        { "get", "/diagnostics" },
        { "get", "/local-config" }, { "post", "/local-config" },
        { "get", "/stacks" }, { "post", "/stacks" }, { "delete", "/stacks/{stack}" }, { "post", "/stacks/{stack}/up" }, { "post", "/stacks/{stack}/down" }
    };

    /// <summary>The routes Desktop calls with a folder's `dir` (and `scope` for writes), as `ConfigTarget` sends them.</summary>
    [Theory]
    [InlineData("/connections")]
    [InlineData("/connections/{name}")]
    [InlineData("/connections/{name}/rename")]
    [InlineData("/connections/{name}/connect")]
    [InlineData("/servers")]
    [InlineData("/servers/{name}")]
    [InlineData("/current-server")]
    public void EveryRouteDesktopCallsWithAFolderTakesDirAndScope(string path)
    {
        var item = (YamlMappingNode)((YamlMappingNode)Root().Children["paths"]).Children[path];
        Assert.True(item.Children.TryGetValue("parameters", out var parameters), $"{path} has no parameters");
        var references = ((YamlSequenceNode)parameters!).Children.OfType<YamlMappingNode>()
            .Select(p => p.Children.TryGetValue("$ref", out var r) ? ((YamlScalarNode)r).Value : null).ToHashSet();
        Assert.Contains("#/components/parameters/Dir", references);
        Assert.Contains("#/components/parameters/Scope", references);
        var scope = (YamlMappingNode)((YamlMappingNode)((YamlMappingNode)((YamlMappingNode)Root().Children["components"]).Children["parameters"]).Children["Scope"]).Children["schema"];
        Assert.Equal([ConfigTarget.LocalScope, ConfigTarget.GlobalScope], ((YamlSequenceNode)scope.Children["enum"]).Children.Select(n => ((YamlScalarNode)n).Value));
    }

    /// <summary>The error codes Desktop words itself (MainViewModel.ErrorMessage) are the daemon's.</summary>
    [Fact]
    public void EveryErrorCodeDesktopWordsIsInTheSpecification()
    {
        var schema = (YamlMappingNode)((YamlMappingNode)((YamlMappingNode)Root().Children["components"]).Children["schemas"]).Children["APIError"];
        var codes = ((YamlSequenceNode)((YamlMappingNode)((YamlMappingNode)schema.Children["properties"]).Children["error_code"]).Children["enum"])
            .Children.Select(n => ((YamlScalarNode)n).Value).ToHashSet();
        foreach (var code in new[] { "local_config_not_found", "local_config_exists", "auto_port_ambiguous", "local_port_not_listening",
                     "stack_not_found", "stack_exists", "stack_invalid", "stack_file_not_found", "stack_name_changed", "not_logged_in" })
            Assert.Contains(code, codes);
    }

    [Theory]
    [MemberData(nameof(DesktopRoutes))]
    public void EveryRouteDesktopCallsIsInTheSpecification(string method, string path)
    {
        var paths = (YamlMappingNode)Root().Children["paths"];
        Assert.True(paths.Children.TryGetValue(path, out var item), $"{path} is not in docs/api/qalum-daemon.yaml");
        Assert.True(((YamlMappingNode)item!).Children.ContainsKey(method), $"{method.ToUpperInvariant()} {path} is not in docs/api/qalum-daemon.yaml");
    }

    /// <summary>The 1.1 and 1.2 schemas and fields Desktop reads or sends, by their specification names.</summary>
    [Theory]
    [InlineData("ServerRequest", "name,host")]
    [InlineData("CurrentServerRequest", "server")]
    [InlineData("ConnectionRequest", "name,app,service_host,service_port,service_auto,service_dir,service_port_range,service_protocol,service_sni,service_tls_verify,detach,inspect,inspect_max_entries,inspect_max_mb,restart")]
    [InlineData("ConnectionRenameRequest", "name")]
    [InlineData("Connection", "source,service_auto,service_dir,service_port_range,restart,inspect_max_entries,inspect_max_mb")]
    [InlineData("ServerInfo", "source,current,device_key")]
    [InlineData("ConnectRequest", "detach,server,pid")]
    [InlineData("AutoCandidate", "port,host,pid,process,cwd")]
    [InlineData("APIError", "candidates,connection,server")]
    [InlineData("LocalConfigInfo", "root,file")]
    [InlineData("LocalConfigInitRequest", "dir")]
    [InlineData("StackRequest", "file")]
    [InlineData("StackInfo", "name,file,dir,current_server,error,connections")]
    [InlineData("StackConnection", "name,tunnel_name,state,profiles,tunnel")]
    [InlineData("StackUpRequest", "profiles,detach,pids")]
    [InlineData("TunnelInfo", "scope,dir,stack,stack_connection,public")]
    [InlineData("CredentialInfo", "server,host,stored,state")]
    [InlineData("CredentialLogoutResult", "server,removed,revoked,server_clear,warning")]
    [InlineData("DiagnosticResult", "check,status,message")]
    [InlineData("DaemonEvent", "type,action,resource")]
    [InlineData("RemoteRequest", "enabled,manage_connections")]
    [InlineData("RemoteStatus", "manage_connections")]
    [InlineData("Status", "config_home")]
    public void EverySchemaFieldDesktopUsesIsInTheSpecification(string schema, string fields)
    {
        var schemas = (YamlMappingNode)((YamlMappingNode)Root().Children["components"]).Children["schemas"];
        Assert.True(schemas.Children.TryGetValue(schema, out var node), $"schema {schema} is not in docs/api/qalum-daemon.yaml");
        var properties = (YamlMappingNode)((YamlMappingNode)node!).Children["properties"];
        foreach (var field in fields.Split(','))
            Assert.True(properties.Children.ContainsKey(field), $"{schema}.{field} is not in docs/api/qalum-daemon.yaml");
    }

    private static YamlMappingNode Root()
    {
        var document = new YamlStream();
        document.Load(new StringReader(File.ReadAllText(Path.Combine(AppContext.BaseDirectory, "qalum-daemon.yaml"))));
        return (YamlMappingNode)document.Documents[0].RootNode;
    }

    private static JsonNode ToJson(YamlNode example, YamlMappingNode schema, YamlMappingNode schemas)
    {
        if (schema.Children.TryGetValue("$ref", out var reference))
            schema = (YamlMappingNode)schemas.Children[((YamlScalarNode)reference).Value!.Split('/')[^1]];
        if (example is YamlMappingNode map)
        {
            var obj = new JsonObject();
            schema.Children.TryGetValue("properties", out var properties);
            schema.Children.TryGetValue("additionalProperties", out var additional);
            foreach (var (key, value) in map.Children)
            {
                var name = ((YamlScalarNode)key).Value!;
                var field = properties is YamlMappingNode props && props.Children.TryGetValue(name, out var item) ? item : additional;
                Assert.NotNull(field);
                obj[name] = ToJson(value, (YamlMappingNode)field, schemas);
            }
            return obj;
        }
        if (example is YamlSequenceNode sequence)
            return new JsonArray(sequence.Children.Select(x => ToJson(x, (YamlMappingNode)schema.Children["items"], schemas)).ToArray());
        var text = ((YamlScalarNode)example).Value!;
        var kind = schema.Children.TryGetValue("type", out var scalarType) ? ((YamlScalarNode)scalarType).Value : "string";
        return kind switch
        {
            "integer" => JsonValue.Create(long.Parse(text))!,
            "boolean" => JsonValue.Create(bool.Parse(text))!,
            _ => JsonValue.Create(text)!
        };
    }

    private static void Compare(JsonNode expected, JsonNode actual, string path)
    {
        if (expected is JsonObject obj)
        {
            var actualObj = Assert.IsType<JsonObject>(actual);
            Assert.Equal(obj.Select(x => x.Key).Order(), actualObj.Select(x => x.Key).Order());
            foreach (var (key, value) in obj) Compare(value!, actualObj[key]!, path + "." + key);
        }
        else if (expected is JsonArray array)
        {
            var actualArray = Assert.IsType<JsonArray>(actual);
            Assert.Equal(array.Count, actualArray.Count);
            for (var i = 0; i < array.Count; i++) Compare(array[i]!, actualArray[i]!, path + $"[{i}]");
        }
        else if (!JsonNode.DeepEquals(expected, actual))
        {
            // Go emits nanosecond RFC3339 timestamps; .NET stores 100ns ticks.
            Assert.True(DateTimeOffset.TryParse(expected.ToString(), out var left) &&
                        DateTimeOffset.TryParse(actual.ToString(), out var right) && Math.Abs((left - right).Ticks) <= 1,
                        $"{path}: expected {expected}, got {actual}");
        }
    }
}
