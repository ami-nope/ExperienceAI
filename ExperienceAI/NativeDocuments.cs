using System.Diagnostics;
using System.IO;
using System.IO.Compression;
using System.Text;
using System.Xml;
using System.Xml.Linq;

namespace ExperienceAI;

internal sealed class NativeDocumentCapability(
    NativeSettingsStore settings,
    IProcessStarter? processStarter = null)
{
    private const int MaxDocumentCharacters = 30_000;
    private readonly IProcessStarter _processStarter = processStarter ?? new SystemProcessStarter();
    private readonly bool _usesLiveProcessStarter = processStarter is null or SystemProcessStarter;

    internal CommandReply Create(RemoteCommand command)
    {
        if (string.IsNullOrWhiteSpace(command.Title) || command.Title.Length > 120 ||
            string.IsNullOrWhiteSpace(command.Content) || command.Content.Length > MaxDocumentCharacters)
            return Failure(command, "A document title and content of at most 30,000 characters are required.");
        if (command.Folder is not ("configured" or "documents"))
            return Failure(command, "The folder must be configured or documents.");

        var format = command.Format?.ToLowerInvariant();
        if (format is not ("txt" or "docx"))
            return Failure(command, "The document format must be txt or docx.");
        if (!TryFileName(command.Title, out var fileName))
            return Failure(command, "The title contains no valid file-name characters.");

        try
        {
            var root = command.Folder == "configured"
                ? settings.Current.DocumentFolder
                : Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments), "ExperienceAI");
            Directory.CreateDirectory(root);
            var path = Path.Combine(root, fileName + (format == "docx" ? ".docx" : ".txt"));
            using var stream = new FileStream(path, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None);
            if (format == "docx")
                WriteDocx(stream, command.Content);
            else
                WriteText(stream, command.Content);
            return new CommandReply(command.Id, true, "The document was created.", JsonData(new { format }));
        }
        catch (IOException)
        {
            return Failure(command, "The document could not be created without replacing an existing file.",
                "document_write_failed");
        }
        catch (UnauthorizedAccessException)
        {
            return Failure(command, "Windows denied access to the configured document folder.", "access_denied");
        }
    }

    internal async Task<CommandReply> ExecuteActionAsync(
        RemoteCommand command,
        NativeWindowManager windowManager,
        NativeTextInputCapability textInput,
        CancellationToken cancellationToken)
    {
        var operation = command.Operation?.ToLowerInvariant();
        if (operation == "save")
        {
            return await textInput.ExecuteShortcutAsync(new RemoteCommand
            {
                Id = command.Id,
                Command = "keyboard_shortcut",
                Shortcut = "save",
                App = command.App,
                WindowTitle = command.WindowTitle
            }, cancellationToken).ConfigureAwait(false);
        }

        var folder = string.IsNullOrWhiteSpace(command.Folder) ? "configured" : command.Folder.ToLowerInvariant();
        if (folder is not ("configured" or "documents"))
            return Failure(command, "The folder must be configured or documents.");

        var root = Path.GetFullPath(folder == "configured"
            ? settings.Current.DocumentFolder
            : Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.MyDocuments), "ExperienceAI"));

        if (operation == "list")
            return ListDocuments(command, root, folder);

        if (operation is not ("read" or "open" or "append" or "replace"))
            return Failure(command, "operation must be list, read, open, append, replace, or save.", "invalid_document_operation");

        var format = string.IsNullOrWhiteSpace(command.Format) ? "txt" : command.Format.ToLowerInvariant();
        if (format is not ("txt" or "docx"))
            return Failure(command, "The document format must be txt or docx.");

        if (!TryResolveDocumentPath(root, command.Title, format, out var path))
            return Failure(command, "A valid document title without path traversal is required.", "invalid_document_title");

        if (!File.Exists(path))
            return Failure(command, "The requested document does not exist in the authorized folder.", "document_not_found");

        switch (operation)
        {
            case "read":
                return ReadDocument(command, path, format);
            case "open":
                return await OpenDocumentAsync(command, path, format, windowManager, cancellationToken)
                    .ConfigureAwait(false);
            case "append":
            case "replace":
                return UpdateDocument(command, path, format, operation == "append");
            default:
                return Failure(command, "Unsupported document operation.", "invalid_document_operation");
        }
    }

    private static CommandReply ListDocuments(RemoteCommand command, string root, string folder)
    {
        if (!Directory.Exists(root))
            return new CommandReply(command.Id, true, "No documents found.", JsonData(Array.Empty<object>()));
        try
        {
            var items = Directory.EnumerateFiles(root)
                .Where(file =>
                {
                    var ext = Path.GetExtension(file);
                    return string.Equals(ext, ".txt", StringComparison.OrdinalIgnoreCase) ||
                           string.Equals(ext, ".docx", StringComparison.OrdinalIgnoreCase);
                })
                .Take(100)
                .Select(file =>
                {
                    var info = new FileInfo(file);
                    return new
                    {
                        title = Path.GetFileNameWithoutExtension(file),
                        format = Path.GetExtension(file).TrimStart('.').ToLowerInvariant(),
                        size_bytes = info.Length,
                        modified_utc = info.LastWriteTimeUtc.ToString("O"),
                        folder
                    };
                })
                .OrderByDescending(item => item.modified_utc, StringComparer.Ordinal)
                .ToArray();
            return new CommandReply(command.Id, true, $"{items.Length} documents listed.", JsonData(items));
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException)
        {
            return Failure(command, "Windows denied access to the document folder.", "access_denied");
        }
    }

    private static CommandReply ReadDocument(RemoteCommand command, string path, string format)
    {
        try
        {
            var content = format == "docx"
                ? ReadDocx(path)
                : File.ReadAllText(path, new UTF8Encoding(encoderShouldEmitUTF8Identifier: false));
            var truncated = content.Length > MaxDocumentCharacters;
            if (truncated)
                content = content[..MaxDocumentCharacters];
            return new CommandReply(command.Id, true, "Document read.",
                JsonData(new { title = Path.GetFileNameWithoutExtension(path), format, content, truncated }));
        }
        catch (Exception ex) when (ex is IOException or InvalidDataException or XmlException or UnauthorizedAccessException)
        {
            return Failure(command, "The document could not be read: " + ex.Message, "document_read_failed");
        }
    }

    private async Task<CommandReply> OpenDocumentAsync(
        RemoteCommand command,
        string path,
        string format,
        NativeWindowManager windowManager,
        CancellationToken cancellationToken)
    {
        try
        {
            using var process = _processStarter.Start(new ProcessStartInfo(path) { UseShellExecute = true });
            long? activationMs = null;
            if (process is not null || _usesLiveProcessStarter)
            {
                var titleFragment = Path.GetFileNameWithoutExtension(path);
                var activation = await windowManager.WaitForAndFocusTitleAsync(
                    titleFragment, TimeSpan.FromMilliseconds(2000), cancellationToken).ConfigureAwait(false);
                activationMs = activation.ActivationMs;
            }
            return new CommandReply(command.Id, true, "Document opened.",
                JsonData(new { title = Path.GetFileNameWithoutExtension(path), format }),
                WindowActivationMs: activationMs);
        }
        catch (Exception ex) when (ex is System.ComponentModel.Win32Exception or InvalidOperationException or IOException)
        {
            return Failure(command, "Windows could not open the document: " + ex.Message, "document_open_failed");
        }
    }

    private static CommandReply UpdateDocument(RemoteCommand command, string path, string format, bool append)
    {
        if (string.IsNullOrEmpty(command.Content) || command.Content.Length > MaxDocumentCharacters)
            return Failure(command, "Content of 1-30,000 characters is required.");

        var directory = Path.GetDirectoryName(path)!;
        var temporary = Path.Combine(directory, "." + Guid.NewGuid().ToString("N") + ".tmp");
        try
        {
            string updated;
            if (append)
            {
                var existing = format == "docx"
                    ? ReadDocx(path)
                    : File.ReadAllText(path, new UTF8Encoding(encoderShouldEmitUTF8Identifier: false));
                updated = existing.Length == 0 ? command.Content : existing + "\n" + command.Content;
                if (updated.Length > MaxDocumentCharacters)
                    return Failure(command, "Updated document exceeds the 30,000 character limit.", "document_too_large");
            }
            else
            {
                updated = command.Content;
            }

            using (var stream = new FileStream(temporary, FileMode.CreateNew, FileAccess.ReadWrite, FileShare.None))
            {
                if (format == "docx")
                    WriteDocx(stream, updated);
                else
                    WriteText(stream, updated);
            }
            File.Move(temporary, path, overwrite: true);
            return new CommandReply(command.Id, true, append ? "Document updated." : "Document replaced.",
                JsonData(new { title = Path.GetFileNameWithoutExtension(path), format, length = updated.Length }));
        }
        catch (Exception ex) when (ex is IOException or InvalidDataException or XmlException or UnauthorizedAccessException)
        {
            return Failure(command, "The document could not be updated: " + ex.Message, "document_write_failed");
        }
        finally
        {
            try
            {
                if (File.Exists(temporary))
                    File.Delete(temporary);
            }
            catch (IOException)
            {
            }
        }
    }

    private static string ReadDocx(string path)
    {
        using var archive = ZipFile.OpenRead(path);
        var entry = archive.GetEntry("word/document.xml")
            ?? throw new InvalidDataException("DOCX archive is missing word/document.xml.");
        using var stream = entry.Open();
        var doc = XDocument.Load(stream);
        XNamespace w = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
        var paragraphs = doc.Descendants(w + "p")
            .Select(p => string.Concat(p.Descendants(w + "t").Select(t => t.Value)));
        return string.Join("\n", paragraphs);
    }

    private static bool TryResolveDocumentPath(string root, string? title, string format, out string fullPath)
    {
        fullPath = string.Empty;
        if (string.IsNullOrWhiteSpace(title) || title.Length > 120)
            return false;
        if (title.Contains('/') || title.Contains('\\') || title.Contains("..", StringComparison.Ordinal) || title.Contains(':'))
            return false;
        if (!TryFileName(title, out var fileName))
            return false;

        var normalizedRoot = Path.GetFullPath(root).TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar)
            + Path.DirectorySeparatorChar;
        var candidate = Path.GetFullPath(Path.Combine(normalizedRoot, fileName + "." + format));
        if (!candidate.StartsWith(normalizedRoot, StringComparison.OrdinalIgnoreCase))
            return false;

        fullPath = candidate;
        return true;
    }

    private static void WriteText(Stream stream, string content)
    {
        using var writer = new StreamWriter(stream, new UTF8Encoding(encoderShouldEmitUTF8Identifier: false), leaveOpen: true);
        writer.Write(content);
    }

    private static void WriteDocx(Stream stream, string content)
    {
        using var archive = new ZipArchive(stream, ZipArchiveMode.Create, leaveOpen: true);
        WriteEntry(archive, "[Content_Types].xml",
            "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>" +
            "<Types xmlns=\"http://schemas.openxmlformats.org/package/2006/content-types\">" +
            "<Default Extension=\"rels\" ContentType=\"application/vnd.openxmlformats-package.relationships+xml\"/>" +
            "<Default Extension=\"xml\" ContentType=\"application/xml\"/>" +
            "<Override PartName=\"/word/document.xml\" ContentType=\"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml\"/>" +
            "</Types>");
        WriteEntry(archive, "_rels/.rels",
            "<?xml version=\"1.0\" encoding=\"UTF-8\" standalone=\"yes\"?>" +
            "<Relationships xmlns=\"http://schemas.openxmlformats.org/package/2006/relationships\">" +
            "<Relationship Id=\"rId1\" Type=\"http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument\" Target=\"word/document.xml\"/>" +
            "</Relationships>");
        var document = archive.CreateEntry("word/document.xml", CompressionLevel.Fastest);
        using var documentStream = document.Open();
        using var writer = XmlWriter.Create(documentStream, new XmlWriterSettings
        {
            Encoding = new UTF8Encoding(encoderShouldEmitUTF8Identifier: false),
            OmitXmlDeclaration = false
        });
        const string wordNs = "http://schemas.openxmlformats.org/wordprocessingml/2006/main";
        writer.WriteStartDocument(true);
        writer.WriteStartElement("w", "document", wordNs);
        writer.WriteAttributeString("xmlns", "r", null, "http://schemas.openxmlformats.org/officeDocument/2006/relationships");
        writer.WriteStartElement("w", "body", wordNs);
        foreach (var line in content.Replace("\r\n", "\n", StringComparison.Ordinal).Replace('\r', '\n').Split('\n'))
        {
            writer.WriteStartElement("w", "p", wordNs);
            writer.WriteStartElement("w", "r", wordNs);
            writer.WriteStartElement("w", "t", wordNs);
            if (line.Length > 0 && (char.IsWhiteSpace(line[0]) || char.IsWhiteSpace(line[^1])))
                writer.WriteAttributeString("xml", "space", null, "preserve");
            writer.WriteString(line);
            writer.WriteEndElement();
            writer.WriteEndElement();
            writer.WriteEndElement();
        }
        writer.WriteStartElement("w", "sectPr", wordNs);
        writer.WriteEndElement();
        writer.WriteEndElement();
        writer.WriteEndElement();
        writer.WriteEndDocument();
    }

    private static void WriteEntry(ZipArchive archive, string name, string content)
    {
        var entry = archive.CreateEntry(name, CompressionLevel.Fastest);
        using var writer = new StreamWriter(entry.Open(), new UTF8Encoding(encoderShouldEmitUTF8Identifier: false));
        writer.Write(content);
    }

    private static bool TryFileName(string title, out string fileName)
    {
        var invalid = Path.GetInvalidFileNameChars();
        var sanitized = new string(title.Trim().Select(character =>
            invalid.Contains(character) || character is '/' or '\\' or ':' ? '_' : character).ToArray()).TrimEnd(' ', '.');
        if (sanitized.Length > 80)
            sanitized = sanitized[..80].TrimEnd(' ', '.');
        var deviceName = sanitized.Split('.')[0];
        var reserved = new HashSet<string>(StringComparer.OrdinalIgnoreCase)
            { "CON", "PRN", "AUX", "NUL", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
              "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9" };
        fileName = sanitized;
        return sanitized.Length > 0 && !reserved.Contains(deviceName);
    }

    private static System.Text.Json.JsonElement JsonData<T>(T value) =>
        System.Text.Json.JsonSerializer.SerializeToElement(value);

    private static CommandReply Failure(RemoteCommand command, string message, string code = "invalid_document_request") =>
        new(command.Id, false, message, ErrorCode: code);
}
