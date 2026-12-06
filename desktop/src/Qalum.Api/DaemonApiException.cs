using System.Net;

namespace Qalum.Api;

public sealed class DaemonApiException(HttpStatusCode statusCode, ApiError error)
    : Exception(error.Error)
{
    public HttpStatusCode StatusCode { get; } = statusCode;
    public ApiError Details { get; } = error;
    public string? ErrorCode => Details.ErrorCode;
    public int ExitCode => Details.ExitCode;
}

public enum DaemonVersionProblem { Invalid, DaemonTooOld, DesktopTooOld }

/// <summary>
/// The daemon and this desktop share no API version. The message is English; a user interface words it from
/// <see cref="Problem"/> and the versions (null when the daemon reported no usable range).
/// </summary>
public sealed class DaemonVersionException(DaemonVersionProblem problem, string message, Version? lowest = null, Version? highest = null, Version? required = null)
    : Exception(message)
{
    public DaemonVersionProblem Problem { get; } = problem;
    public Version? Lowest { get; } = lowest;
    public Version? Highest { get; } = highest;
    public Version? Required { get; } = required;
}
