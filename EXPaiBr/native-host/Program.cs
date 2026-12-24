using System.IO.Pipes;
using ExperienceAI;

if (args.FirstOrDefault() != "chrome-extension://nkjnkkpibenkbdadagcoakomaklaebei/")
    return 2;
try
{
    using var pipe = new NamedPipeClientStream(".", BrowserPipe.Name, PipeDirection.InOut,
        PipeOptions.Asynchronous | PipeOptions.CurrentUserOnly);
    await pipe.ConnectAsync(3000);
    BrowserPipe.Authenticate(pipe, true);
    var stdin = Console.OpenStandardInput();
    var stdout = Console.OpenStandardOutput();
    static async Task Relay(Stream source, Stream destination)
    {
        while (true)
            await BrowserPipe.Write(destination, await BrowserPipe.Read(source, default), default);
    }
    await await Task.WhenAny(Task.Run(() => Relay(stdin, pipe)), Relay(pipe, stdout));
    return 0;
}
catch (Exception ex)
{
    Console.Error.WriteLine("EXPaiBr connection closed (" + ex.GetType().Name + ")");
    return 1;
}
