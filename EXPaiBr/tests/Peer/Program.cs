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

var tReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "read_title"
}, lifetime.Token);
Console.WriteLine("read_title: " + tReply.Message);
if (!tReply.Ok || !tReply.Data.ToString()!.Contains("expaibr_dom") || !tReply.Message.Contains("Artificial Intelligence")) return 1;

var hReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "read_headings", Limit = 3
}, lifetime.Token);
Console.WriteLine("read_headings(limit=3): " + hReply.Message);
if (!hReply.Ok || !hReply.Data.ToString()!.Contains("Overview")) return 2;
var hCount = hReply.Data!.Value.GetProperty("headings").GetArrayLength();
if (hCount != 3) { Console.WriteLine($"Expected 3 headings, got {hCount}"); return 3; }

var sReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "find_section", Target = "glossary"
}, lifetime.Token);
Console.WriteLine("find_section: " + sReply.Message);
if (!sReply.Ok || !sReply.Data.ToString()!.Contains("Postcondition")) return 4;

var swReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "switch_tab", Target = "Artificial Intelligence"
}, lifetime.Token);
Console.WriteLine("switch_tab: " + swReply.Message);
if (!swReply.Ok) return 5;

var missReply = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "click_element", Target = "DoesNotExistControl"
}, lifetime.Token);
Console.WriteLine("missing control: ok=" + missReply.Ok + " err=" + missReply.ErrorCode);
if (missReply.Ok || missReply.ErrorCode != "dom_element_not_found") return 6;

// Full Netflix-style SPA workflow over the real native messaging host (zero desktop Visual Autopilot!):
var p1 = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "select_profile", Target = "AMIYA"
}, lifetime.Token);
Console.WriteLine("select_profile: ok=" + p1.Ok + " msg=" + p1.Message);
if (!p1.Ok) return 7;

// Already-selected profile must succeed cleanly with already_completed=true instead of failing!
var p2 = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "select_profile", Target = "AMIYA"
}, lifetime.Token);
Console.WriteLine("select_profile (already selected): ok=" + p2.Ok + " already=" + p2.Data!.Value.GetProperty("already_completed").GetBoolean());
if (!p2.Ok || !p2.Data!.Value.GetProperty("already_completed").GetBoolean()) return 8;

var sr = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "search", Query = "Breaking Bad"
}, lifetime.Token);
Console.WriteLine("search: ok=" + sr.Ok + " msg=" + sr.Message);
if (!sr.Ok) return 9;

var sh = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "click_element", Target = "Breaking Bad Show Page"
}, lifetime.Token);
Console.WriteLine("open show page: ok=" + sh.Ok + " msg=" + sh.Message);
if (!sh.Ok) return 10;

var pm = await dispatcher.DispatchAsync(new RemoteCommand
{
    Command = "browser_dom_action", Id = Guid.NewGuid().ToString("D"), Operation = "play_media", Target = "Play"
}, lifetime.Token);
Console.WriteLine("play_media: ok=" + pm.Ok + " msg=" + pm.Message + " data=" + pm.Data);
if (!pm.Ok || !pm.Data!.Value.GetProperty("playback").GetProperty("playing").GetBoolean()) return 11;

Console.WriteLine("Verified Windows EXPaiBr v2 full Netflix-style SPA + playback verification via native messaging host");
await Task.Delay(250);
((IDisposable)companion.GetField("_peer", flags)!.GetValue(null)!).Dispose();
await listener;
return 0;
