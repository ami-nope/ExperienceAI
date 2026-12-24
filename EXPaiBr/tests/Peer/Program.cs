using System.Reflection;
using ExperienceAI;

// Exercise the shipping pipe listener and dispatcher without starting WPF,
// connecting a real device account or requiring provider credentials.
var companion = typeof(RemoteCommand).Assembly.GetType("ExperienceAI.BrowserCompanion")!;
var flags = BindingFlags.Static | BindingFlags.NonPublic;
using var lifetime = new CancellationTokenSource(TimeSpan.FromMinutes(2));
var listener = (Task)companion.GetMethod("ListenAsync", flags)!.Invoke(null, [lifetime.Token])!;
var armed = companion.GetField("_armed", flags)!;
while (!(bool)armed.GetValue(null)!) await Task.Delay(50, lifetime.Token);
var dispatcher = new RestrictedCommandDispatcher();

var hReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "read_headings"
}, lifetime.Token);
Console.WriteLine("read_headings: " + hReply.Message);
if (!hReply.Ok || !hReply.Data.ToString()!.Contains("Overview")) return 1;

var sReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "find_section", Target = "glossary"
}, lifetime.Token);
Console.WriteLine("find_section: " + sReply.Message);
if (!sReply.Ok || !sReply.Data.ToString()!.Contains("Postcondition")) return 2;

Console.WriteLine("Verified Windows read_headings and find_section via native messaging host");
await Task.Delay(250);
((IDisposable)companion.GetField("_peer", flags)!.GetValue(null)!).Dispose();
await listener;
return 0;
