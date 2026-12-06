using System.IO.Pipes;
using System.Net.Sockets;
using System.Runtime.InteropServices;
using System.Security.Cryptography;
using System.Text;

namespace Qalum.Desktop.Services;

/// <summary>How a start that opens the window ends when it is not the only Desktop of its preferences directory.</summary>
public enum ClaimOutcome
{
    /// <summary>This start holds the lock: it is the Desktop, and opens the window.</summary>
    First,
    /// <summary>The running Desktop was asked to show its window and said it did.</summary>
    Shown,
    /// <summary>A <c>--minimized</c> start (login autostart) found Desktop already running: nothing to do.</summary>
    AlreadyRunning,
    /// <summary>The lock is held but the running Desktop did not answer (still starting, or ending) within the retries.</summary>
    NoAnswer
}

/// <summary>
/// V10: one Desktop per preferences directory (<c>QALUM_DESKTOP_HOME</c>). The first start holds an
/// operating-system exclusive lock on <c>desktop.lock</c> in that directory until the process ends (the
/// system releases it, so a crash leaves nothing behind: the file's existence means nothing). It also
/// listens on a local channel only its owner can reach: a named pipe whose name is derived from the
/// directory (Windows, DACL for the current user only) or <c>desktop.sock</c> in the directory, mode 0600
/// (elsewhere). A later start sends <c>show</c> on the channel and exits; the first Desktop shows its window.
/// </summary>
/// <remarks>
/// The lock is <see cref="FileShare.None"/>: on Windows a sharing-mode lock, elsewhere .NET's
/// <c>flock(LOCK_EX)</c> (advisory, disabled only by <c>DOTNET_SYSTEM_IO_DISABLEFILELOCKING</c>).
/// The protocol is one line each way, UTF-8: the request <c>show</c>, the answer <c>ok</c>.
/// </remarks>
public sealed class SingleInstance : IDisposable
{
    public const string LockFileName = "desktop.lock";
    public const string SocketFileName = "desktop.sock";
    public const string PipePrefix = "qalum-desktop-";
    public const string ShowRequest = "show";
    public const string Acknowledgement = "ok";
    public const string UnknownAnswer = "unknown";
    /// <summary>A request or answer longer than this is not ours.</summary>
    public const int MaxLine = 64;
    private static readonly TimeSpan ExchangeLimit = TimeSpan.FromSeconds(2);

    private readonly FileStream lockFile;
    private readonly object gate = new();
    private Action? showHandler;
    private bool showPending;
    private CancellationTokenSource? listening;
    private Task? serving;
    private Socket? socket;

    private SingleInstance(string directory, FileStream lockFile)
    {
        Directory = directory;
        this.lockFile = lockFile;
        Channel = ChannelAddress(directory, OperatingSystem.IsWindows());
    }

    /// <summary>The preferences directory this instance holds.</summary>
    public string Directory { get; }
    /// <summary>The pipe name (Windows) or socket path this instance listens on.</summary>
    public string Channel { get; }
    /// <summary>Why the channel is not listening, if it could not be opened; the lock is held regardless.</summary>
    public string? ChannelProblem { get; private set; }

    /// <summary>
    /// The channel for a preferences directory. Windows: <c>qalum-desktop-</c> and the first four bytes
    /// of SHA-256 over the full path, lower-cased (paths there are case-insensitive), as hex; the pipe
    /// namespace is shared by every user, so the name is derived from the directory, and the DACL keeps
    /// other users out. Elsewhere: <c>desktop.sock</c> in the directory.
    /// </summary>
    public static string ChannelAddress(string directory, bool windows)
    {
        var full = Normalize(directory);
        if (!windows) return Path.Combine(full, SocketFileName);
        var hash = SHA256.HashData(Encoding.UTF8.GetBytes(full.ToLowerInvariant()));
        return PipePrefix + Convert.ToHexStringLower(hash.AsSpan(0, 4));
    }

    private static string Normalize(string directory)
    {
        var full = Path.GetFullPath(directory);
        var root = Path.GetPathRoot(full) ?? "";
        return full.Length > root.Length ? full.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar) : full;
    }

    /// <summary>What a received line asks for: only <see cref="ShowRequest"/> is a request.</summary>
    public static bool IsShowRequest(string? line) => line == ShowRequest;

    /// <summary>
    /// Takes the lock of <paramref name="directory"/>, creating the directory (0700 when new, outside
    /// Windows) and the lock file (0600). Returns null when another process holds it. Other failures
    /// (the directory cannot be created or written) are thrown.
    /// </summary>
    public static SingleInstance? TryAcquire(string directory)
    {
        directory = Normalize(directory);
        if (OperatingSystem.IsWindows()) System.IO.Directory.CreateDirectory(directory);
        else System.IO.Directory.CreateDirectory(directory, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute);
        var options = new FileStreamOptions { Mode = FileMode.OpenOrCreate, Access = FileAccess.ReadWrite, Share = FileShare.None, BufferSize = 0 };
        if (!OperatingSystem.IsWindows()) options.UnixCreateMode = UnixFileMode.UserRead | UnixFileMode.UserWrite;
        try { return new SingleInstance(directory, new FileStream(Path.Combine(directory, LockFileName), options)); }
        catch (IOException ex) when (ex is not FileNotFoundException and not DirectoryNotFoundException and not PathTooLongException)
        {
            // A sharing violation (Windows) or EWOULDBLOCK from flock (elsewhere): another Desktop holds it.
            return null;
        }
    }

    /// <summary>
    /// Decides a start that opens the window: take the lock, or ask the holder to show its window. A
    /// <c>--minimized</c> start does not ask (it would only hide again). The holder may still be starting
    /// (its channel not yet open) or ending (lock not yet released): each retry tries the lock again first.
    /// </summary>
    public static async Task<(ClaimOutcome Outcome, T? Instance)> ClaimAsync<T>(
        Func<T?> acquire, Func<Task<bool>> requestShow, Func<Task> pause, bool minimized, int attempts) where T : class
    {
        ArgumentOutOfRangeException.ThrowIfLessThan(attempts, 1);
        for (var attempt = 1; ; attempt++)
        {
            if (acquire() is { } instance) return (ClaimOutcome.First, instance);
            if (minimized) return (ClaimOutcome.AlreadyRunning, null);
            if (await requestShow()) return (ClaimOutcome.Shown, null);
            if (attempt >= attempts) return (ClaimOutcome.NoAnswer, null);
            await pause();
        }
    }

    /// <summary>
    /// What to do when another start asks for the window. A request that arrived before a handler was
    /// set (the window not created yet) is delivered when it is set.
    /// </summary>
    public void OnShow(Action handler)
    {
        bool pending;
        lock (gate)
        {
            showHandler = handler;
            pending = showPending;
            showPending = false;
        }
        if (pending) handler();
    }

    private void Show()
    {
        Action? handler;
        lock (gate)
        {
            handler = showHandler;
            if (handler is null) showPending = true;
        }
        handler?.Invoke();
    }

    /// <summary>Starts answering on the channel. A channel that cannot be opened is reported in <see cref="ChannelProblem"/>.</summary>
    public void Listen()
    {
        if (listening is not null) return;
        listening = new CancellationTokenSource();
        var ct = listening.Token;
        if (OperatingSystem.IsWindows())
        {
            NamedPipeServerStream first;
            try { first = CreatePipeServer(Channel); }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
            {
                ChannelProblem = ex.Message;
                return;
            }
            serving = Task.Run(() => ServePipeAsync(first, ct));
            return;
        }
        try
        {
            // The lock is held, so a socket file here is a leftover of a Desktop that ended.
            File.Delete(Channel);
            socket = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
            socket.Bind(new UnixDomainSocketEndPoint(Channel));
            File.SetUnixFileMode(Channel, UnixFileMode.UserRead | UnixFileMode.UserWrite);
            socket.Listen(4);
        }
        catch (Exception ex) when (ex is SocketException or IOException or UnauthorizedAccessException or ArgumentException)
        {
            ChannelProblem = ex.Message;
            socket?.Dispose();
            socket = null;
            return;
        }
        var listener = socket;
        serving = Task.Run(() => ServeSocketAsync(listener, ct));
    }

    /// <summary>
    /// A pipe instance only the current user can open: <see cref="PipeOptions.CurrentUserOnly"/> gives it a
    /// DACL with the current user alone and makes clients check that the server is the current user's.
    /// One instance at a time: a pipe of that name held by another process makes creation fail.
    /// </summary>
    internal static NamedPipeServerStream CreatePipeServer(string name) =>
        new(name, PipeDirection.InOut, 1, PipeTransmissionMode.Byte, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);

    private async Task ServePipeAsync(NamedPipeServerStream server, CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            await using (server)
            {
                try { await server.WaitForConnectionAsync(ct).ConfigureAwait(false); }
                catch (OperationCanceledException) { return; }
                catch (IOException) { }
                if (server.IsConnected) await AnswerAsync(server, ct).ConfigureAwait(false);
            }
            try { server = CreatePipeServer(Channel); }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
            {
                ChannelProblem = ex.Message;
                return;
            }
        }
        await server.DisposeAsync().ConfigureAwait(false);
    }

    private async Task ServeSocketAsync(Socket listener, CancellationToken ct)
    {
        while (!ct.IsCancellationRequested)
        {
            Socket client;
            try { client = await listener.AcceptAsync(ct).ConfigureAwait(false); }
            catch (Exception ex) when (ex is OperationCanceledException or SocketException or ObjectDisposedException) { return; }
            await using var stream = new NetworkStream(client, ownsSocket: true);
            await AnswerAsync(stream, ct).ConfigureAwait(false);
        }
    }

    private async Task AnswerAsync(Stream stream, CancellationToken ct)
    {
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(ct);
        limit.CancelAfter(ExchangeLimit);
        try
        {
            var line = await ReadLineAsync(stream, limit.Token).ConfigureAwait(false);
            var show = IsShowRequest(line);
            if (show) Show();
            await WriteLineAsync(stream, show ? Acknowledgement : UnknownAnswer, limit.Token).ConfigureAwait(false);
            // Let the other side read the answer and hang up first, so closing never drops it.
            await stream.ReadAsync(new byte[1], limit.Token).ConfigureAwait(false);
        }
        catch (Exception ex) when (ex is IOException or OperationCanceledException or ObjectDisposedException or SocketException) { }
    }

    /// <summary>
    /// One attempt to ask the Desktop of <paramref name="directory"/> to show its window: true when it
    /// answered <c>ok</c>. Not listening, another user's channel, or no answer in time is false.
    /// </summary>
    public static async Task<bool> RequestShowAsync(string directory, TimeSpan connectTimeout, CancellationToken ct = default)
    {
        var channel = ChannelAddress(directory, OperatingSystem.IsWindows());
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(ct);
        limit.CancelAfter(connectTimeout + ExchangeLimit);
        try
        {
            if (OperatingSystem.IsWindows())
            {
                await using var pipe = new NamedPipeClientStream(".", channel, PipeDirection.InOut, PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
                await pipe.ConnectAsync((int)connectTimeout.TotalMilliseconds, limit.Token).ConfigureAwait(false);
                LetTheServerTakeTheForeground(pipe);
                return await ExchangeAsync(pipe, limit.Token).ConfigureAwait(false);
            }
            using var client = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
            await client.ConnectAsync(new UnixDomainSocketEndPoint(channel), limit.Token).ConfigureAwait(false);
            await using var stream = new NetworkStream(client, ownsSocket: false);
            return await ExchangeAsync(stream, limit.Token).ConfigureAwait(false);
        }
        catch (Exception ex) when (ex is IOException or TimeoutException or UnauthorizedAccessException or SocketException
            or OperationCanceledException or ArgumentException)
        {
            return false;
        }
    }

    private static async Task<bool> ExchangeAsync(Stream stream, CancellationToken ct)
    {
        await WriteLineAsync(stream, ShowRequest, ct).ConfigureAwait(false);
        return await ReadLineAsync(stream, ct).ConfigureAwait(false) == Acknowledgement;
    }

    // The start the user just made may bring a window to the front; the running Desktop may not unless
    // it is allowed (Windows foreground rules). Best effort: without it the window still shows.
    private static void LetTheServerTakeTheForeground(NamedPipeClientStream pipe)
    {
        if (!OperatingSystem.IsWindows()) return;
        if (GetNamedPipeServerProcessId(pipe.SafePipeHandle, out var pid)) AllowSetForegroundWindow(pid);
    }

    private static async Task WriteLineAsync(Stream stream, string line, CancellationToken ct)
    {
        await stream.WriteAsync(Encoding.UTF8.GetBytes(line + "\n"), ct).ConfigureAwait(false);
        await stream.FlushAsync(ct).ConfigureAwait(false);
    }

    /// <summary>One line, without its newline; null when the other side closed first or sent more than <see cref="MaxLine"/> bytes.</summary>
    private static async Task<string?> ReadLineAsync(Stream stream, CancellationToken ct)
    {
        var buffer = new byte[MaxLine + 1];
        var length = 0;
        while (length < buffer.Length)
        {
            var read = await stream.ReadAsync(buffer.AsMemory(length, 1), ct).ConfigureAwait(false);
            if (read == 0) return null;
            if (buffer[length] == (byte)'\n') return Encoding.UTF8.GetString(buffer, 0, length);
            length++;
        }
        return null;
    }

    /// <summary>Stops answering (Desktop is ending): a later start then waits for the lock instead of being told "ok".</summary>
    public void StopListening()
    {
        var current = listening;
        if (current is null || current.IsCancellationRequested) return;
        current.Cancel();
        socket?.Dispose();
        try { serving?.Wait(TimeSpan.FromSeconds(2)); }
        catch (AggregateException) { }
        if (socket is not null)
        {
            try { File.Delete(Channel); }
            catch (Exception ex) when (ex is IOException or UnauthorizedAccessException) { }
        }
    }

    /// <summary>Stops answering and releases the lock (the file stays; only the lock matters).</summary>
    public void Dispose()
    {
        StopListening();
        listening?.Dispose();
        lockFile.Dispose();
    }

    [DllImport("kernel32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool GetNamedPipeServerProcessId(Microsoft.Win32.SafeHandles.SafePipeHandle pipe, out int processId);
    [DllImport("user32.dll", SetLastError = true)]
    [return: MarshalAs(UnmanagedType.Bool)]
    private static extern bool AllowSetForegroundWindow(int processId);
}
