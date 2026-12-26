using System.Diagnostics;
using System.Drawing;
using System.Drawing.Imaging;
using System.IO;
using System.Runtime.InteropServices;
using System.Windows.Forms;
using Windows.Graphics.Imaging;
using Windows.Media.Ocr;
using Windows.Storage.Streams;

namespace ExperienceAI.LocalAI;

internal sealed record OcrWordBox(string Text, int X, int Y, int Width, int Height);

internal sealed record OcrRegionResult(bool Available, string Text, IReadOnlyList<OcrWordBox> Words, long ElapsedMs);

/// <summary>
/// Built-in Windows 10/11 local OCR and cropped screen capture service.
/// Zero extra NuGet dependencies; gracefully degrades if no OCR language pack is installed.
/// </summary>
internal sealed class LocalOcrService
{
    private readonly Lazy<OcrEngine?> _engine = new(CreateEngineSafe);

    internal bool IsAvailable => _engine.Value is not null;

    private static OcrEngine? CreateEngineSafe()
    {
        try
        {
            return OcrEngine.TryCreateFromUserProfileLanguages()
                ?? OcrEngine.TryCreateFromLanguage(new Windows.Globalization.Language("en-US"));
        }
        catch
        {
            return null;
        }
    }

    internal static Rectangle ClampToVirtualScreen(int x, int y, int width, int height)
    {
        var screen = SystemInformation.VirtualScreen;
        var left = Math.Max(screen.Left, x);
        var top = Math.Max(screen.Top, y);
        var right = Math.Min(screen.Right, x + Math.Max(1, width));
        var bottom = Math.Min(screen.Bottom, y + Math.Max(1, height));
        return new Rectangle(left, top, Math.Max(1, right - left), Math.Max(1, bottom - top));
    }

    internal static Bitmap CaptureRegionBitmap(int x, int y, int width, int height)
    {
        var rect = ClampToVirtualScreen(x, y, width, height);
        var bitmap = new Bitmap(rect.Width, rect.Height, PixelFormat.Format32bppArgb);
        using var graphics = Graphics.FromImage(bitmap);
        graphics.CopyFromScreen(rect.Left, rect.Top, 0, 0, rect.Size, CopyPixelOperation.SourceCopy);
        return bitmap;
    }

    internal static string CaptureCroppedRegionPngBase64(int x, int y, int width, int height)
    {
        using var bitmap = CaptureRegionBitmap(x, y, width, height);
        using var ms = new MemoryStream();
        bitmap.Save(ms, ImageFormat.Png);
        return Convert.ToBase64String(ms.ToArray());
    }

    internal async Task<OcrRegionResult> RecognizeScreenRegionAsync(int x, int y, int width, int height, CancellationToken cancellationToken = default)
    {
        cancellationToken.ThrowIfCancellationRequested();
        using var bitmap = CaptureRegionBitmap(x, y, width, height);
        return await RecognizeBitmapAsync(bitmap, cancellationToken).ConfigureAwait(false);
    }

    internal async Task<OcrRegionResult> RecognizeBitmapAsync(Bitmap bitmap, CancellationToken cancellationToken = default)
    {
        var sw = Stopwatch.StartNew();
        var engine = _engine.Value;
        if (engine is null)
            return new OcrRegionResult(false, string.Empty, [], sw.ElapsedMilliseconds);

        cancellationToken.ThrowIfCancellationRequested();
        using var softwareBitmap = ToBgra8SoftwareBitmap(bitmap);
        var result = await engine.RecognizeAsync(softwareBitmap).AsTask(cancellationToken).ConfigureAwait(false);
        var words = new List<OcrWordBox>();
        foreach (var line in result.Lines)
        {
            foreach (var word in line.Words)
            {
                var r = word.BoundingRect;
                words.Add(new OcrWordBox(word.Text, (int)Math.Round(r.X), (int)Math.Round(r.Y), (int)Math.Round(r.Width), (int)Math.Round(r.Height)));
            }
        }
        return new OcrRegionResult(true, result.Text ?? string.Empty, words, sw.ElapsedMilliseconds);
    }

    private static SoftwareBitmap ToBgra8SoftwareBitmap(Bitmap source)
    {
        var rect = new Rectangle(0, 0, source.Width, source.Height);
        Bitmap? converted = null;
        var target = source;
        if (source.PixelFormat != PixelFormat.Format32bppArgb)
        {
            converted = new Bitmap(source.Width, source.Height, PixelFormat.Format32bppArgb);
            using var g = Graphics.FromImage(converted);
            g.DrawImage(source, rect);
            target = converted;
        }
        try
        {
            var data = target.LockBits(rect, ImageLockMode.ReadOnly, PixelFormat.Format32bppArgb);
            try
            {
                var byteCount = Math.Abs(data.Stride) * data.Height;
                var buffer = new byte[byteCount];
                for (var row = 0; row < data.Height; row++)
                {
                    Marshal.Copy(data.Scan0 + row * data.Stride, buffer, row * Math.Abs(data.Stride), Math.Abs(data.Stride));
                }
                using var writer = new DataWriter();
                writer.WriteBytes(buffer);
                var ibuf = writer.DetachBuffer();
                return SoftwareBitmap.CreateCopyFromBuffer(ibuf, BitmapPixelFormat.Bgra8, target.Width, target.Height, BitmapAlphaMode.Premultiplied);
            }
            finally
            {
                target.UnlockBits(data);
            }
        }
        finally
        {
            converted?.Dispose();
        }
    }
}
