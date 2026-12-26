using System.Collections.ObjectModel;
using System.ComponentModel;
using System.IO;
using System.Text.Json;
using System.Windows;
using Forms = System.Windows.Forms;

namespace ExperienceAI;

internal sealed class ApplicationPathEditor(string id, string displayName, string? executablePath) : INotifyPropertyChanged
{
    private string? _executablePath = executablePath;

    public string Id { get; } = id;
    public string DisplayName { get; } = displayName;

    public string? ExecutablePath
    {
        get => _executablePath;
        set
        {
            if (_executablePath == value) return;
            _executablePath = value;
            PropertyChanged?.Invoke(this, new PropertyChangedEventArgs(nameof(ExecutablePath)));
        }
    }

    public event PropertyChangedEventHandler? PropertyChanged;
}

public partial class NativeSettingsWindow : Window
{
    private readonly NativeSettingsStore _settings;
    private readonly ObservableCollection<ApplicationPathEditor> _applications;

    internal NativeSettingsWindow(NativeSettingsStore settings)
    {
        InitializeComponent();
        _settings = settings;
        var current = settings.Current;
        _applications = new ObservableCollection<ApplicationPathEditor>(
            NativeApplicationCatalog.Definitions.Select(definition =>
                new ApplicationPathEditor(definition.Id, definition.DisplayName,
                    current.ApplicationPaths.GetValueOrDefault(definition.Id))));
        ApplicationList.ItemsSource = _applications;
        ScreenshotFolderBox.Text = current.ScreenshotFolder;
        DocumentFolderBox.Text = current.DocumentFolder;
        RoutinesBox.Text = JsonSerializer.Serialize(current.Routines, new JsonSerializerOptions(JsonSerializerDefaults.Web)
        {
            WriteIndented = true
        });
    }

    private void BrowseApplication_Click(object sender, RoutedEventArgs e)
    {
        if (sender is not FrameworkElement { DataContext: ApplicationPathEditor editor })
            return;
        using var picker = new Forms.OpenFileDialog
        {
            Filter = "Applications (*.exe)|*.exe",
            CheckFileExists = true,
            Multiselect = false,
            Title = $"Select {editor.DisplayName}"
        };
        if (picker.ShowDialog() == Forms.DialogResult.OK)
            editor.ExecutablePath = picker.FileName;
    }

    private void BrowseScreenshotFolder_Click(object sender, RoutedEventArgs e)
    {
        using var picker = new Forms.FolderBrowserDialog
        {
            Description = "Choose the Downloads / screenshots folder for ExperienceAI.",
            UseDescriptionForTitle = true,
            ShowNewFolderButton = true,
            SelectedPath = Directory.Exists(ScreenshotFolderBox.Text) ? ScreenshotFolderBox.Text : ""
        };
        if (picker.ShowDialog() == Forms.DialogResult.OK)
            ScreenshotFolderBox.Text = picker.SelectedPath;
    }

    private void BrowseDocumentFolder_Click(object sender, RoutedEventArgs e)
    {
        using var picker = new Forms.FolderBrowserDialog
        {
            Description = "Choose the locally authorized folder for new ExperienceAI documents.",
            UseDescriptionForTitle = true,
            ShowNewFolderButton = true,
            SelectedPath = Directory.Exists(DocumentFolderBox.Text) ? DocumentFolderBox.Text : ""
        };
        if (picker.ShowDialog() == Forms.DialogResult.OK)
            DocumentFolderBox.Text = picker.SelectedPath;
    }

    private void Save_Click(object sender, RoutedEventArgs e)
    {
        try
        {
            var applicationPaths = new Dictionary<string, string>(StringComparer.OrdinalIgnoreCase);
            foreach (var editor in _applications)
            {
                var path = editor.ExecutablePath?.Trim();
                if (string.IsNullOrEmpty(path))
                    continue;
                var fullPath = Path.GetFullPath(path);
                if (!File.Exists(fullPath) || !string.Equals(Path.GetExtension(fullPath), ".exe", StringComparison.OrdinalIgnoreCase))
                    throw new InvalidDataException($"{editor.DisplayName} must point to an existing .exe file.");
                applicationPaths.Add(editor.Id, fullPath);
            }

            var screenshotFolder = string.IsNullOrWhiteSpace(ScreenshotFolderBox.Text)
                ? NativeSettingsStore.DefaultScreenshotFolder
                : Path.GetFullPath(ScreenshotFolderBox.Text.Trim());
            if (!Directory.Exists(screenshotFolder))
                Directory.CreateDirectory(screenshotFolder);
            var documentFolder = Path.GetFullPath(DocumentFolderBox.Text.Trim());
            if (!Directory.Exists(documentFolder))
                throw new InvalidDataException("Choose an existing document folder.");
            var routinesText = string.IsNullOrWhiteSpace(RoutinesBox.Text) ? "{}" : RoutinesBox.Text.Trim();
            var routines = JsonSerializer.Deserialize<Dictionary<string, List<NativeRoutineStep>>>(
                routinesText, new JsonSerializerOptions(JsonSerializerDefaults.Web))
                ?? throw new InvalidDataException("Routines must be a valid JSON object.");
            _settings.Save(new NativeSettingsSnapshot
            {
                ApplicationPaths = applicationPaths,
                DocumentFolder = documentFolder,
                ScreenshotFolder = screenshotFolder,
                BrowserAccessAuthorized = _settings.Current.BrowserAccessAuthorized,
                Routines = routines
            });
            DialogResult = true;
            Close();
        }
        catch (Exception ex) when (ex is IOException or UnauthorizedAccessException or InvalidDataException or ArgumentException or JsonException)
        {
            System.Windows.MessageBox.Show(
                this, ex.Message, "Native capability settings", MessageBoxButton.OK, MessageBoxImage.Warning);
        }
    }
}
