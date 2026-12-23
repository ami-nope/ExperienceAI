using System.IO;
using System.IO.Compression;
using System.Text;
using System.Xml;

namespace ExperienceAI;

internal sealed class NativeDocumentCapability(NativeSettingsStore settings)
{
    private const int MaxDocumentCharacters = 30_000;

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
        writer.WriteStartDocument(true);
        writer.WriteStartElement("w", "document", "http://schemas.openxmlformats.org/wordprocessingml/2006/main");
        writer.WriteAttributeString("xmlns", "r", null, "http://schemas.openxmlformats.org/officeDocument/2006/relationships");
        writer.WriteStartElement("w", "body");
        foreach (var line in content.Replace("\r\n", "\n", StringComparison.Ordinal).Replace('\r', '\n').Split('\n'))
        {
            writer.WriteStartElement("w", "p");
            writer.WriteStartElement("w", "r");
            writer.WriteStartElement("w", "t");
            if (line.Length > 0 && (char.IsWhiteSpace(line[0]) || char.IsWhiteSpace(line[^1])))
                writer.WriteAttributeString("xml", "space", null, "preserve");
            writer.WriteString(line);
            writer.WriteEndElement();
            writer.WriteEndElement();
            writer.WriteEndElement();
        }
        writer.WriteStartElement("w", "sectPr");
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
