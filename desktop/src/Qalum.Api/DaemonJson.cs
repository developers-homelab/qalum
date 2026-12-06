using System.Text.Json;
using System.Text.Json.Serialization;

namespace Qalum.Api;

public static class DaemonJson
{
    // Unknown properties are deliberately ignored: additive daemon fields do not
    // change the API version. Null properties are omitted on requests.
    public static JsonSerializerOptions Options { get; } = new()
    {
        DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull,
        PropertyNameCaseInsensitive = false
    };
}
