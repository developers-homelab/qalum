using System.Runtime.CompilerServices;
using System.Text.Json;

namespace Qalum.Api;

/// <summary>
/// An established event subscription. Creation completes after daemon response
/// headers, so callers can obtain their snapshot after the daemon subscribes.
/// </summary>
public sealed class DaemonEventSubscription : IAsyncDisposable
{
    private readonly HttpResponseMessage response;
    private readonly StreamReader reader;
    private readonly CancellationToken lifetime;
    private int consumed;
    private int disposed;

    internal DaemonEventSubscription(HttpResponseMessage response, Stream stream, CancellationToken lifetime)
    {
        this.response = response;
        reader = new StreamReader(stream);
        this.lifetime = lifetime;
    }

    /// <summary>Events are buffered by the transport until enumerated. Enumerate once.</summary>
    public IAsyncEnumerable<DaemonEvent> Events => ReadEventsAsync();

    private async IAsyncEnumerable<DaemonEvent> ReadEventsAsync([EnumeratorCancellation] CancellationToken ct = default)
    {
        ObjectDisposedException.ThrowIf(Volatile.Read(ref disposed) != 0, this);
        if (Interlocked.Exchange(ref consumed, 1) != 0)
            throw new InvalidOperationException("An event subscription can only be enumerated once.");
        using var cancellation = CancellationTokenSource.CreateLinkedTokenSource(lifetime, ct);
        while (await reader.ReadLineAsync(cancellation.Token).ConfigureAwait(false) is { } line)
        {
            if (string.IsNullOrWhiteSpace(line)) continue;
            yield return JsonSerializer.Deserialize<DaemonEvent>(line, DaemonJson.Options)
                ?? throw new JsonException("The daemon returned a null event.");
        }
    }

    public ValueTask DisposeAsync()
    {
        if (Interlocked.Exchange(ref disposed, 1) == 0)
        {
            reader.Dispose();
            response.Dispose();
        }
        return ValueTask.CompletedTask;
    }
}
