using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Linq;
using Unity.CodeEditor;
using UnityEditor;
using UnityEngine;
using VSCodeEditor;
using Debug = UnityEngine.Debug;

namespace See.Unity.Editor
{
    public sealed class SeeScriptEditor : IExternalCodeEditor
    {
        private const string LastConfiguration = "See.Unity.Editor.LastConfiguration";
        private static bool loadingDomain = true;
        private string editorPath;
        private ProjectGeneration generator;

        private static string Root => Directory.GetParent(Application.dataPath).FullName;
        private static string Configuration => EditorUserBuildSettings.activeBuildTarget + "|" +
            string.Join(";", EditorUserBuildSettings.activeScriptCompilationDefines);
        private ProjectGeneration Generator => generator ?? (generator = SeeProjectFiles.Create(Root));

        [InitializeOnLoadMethod]
        private static void Register()
        {
            if (AssetDatabase.IsAssetImportWorkerProcess())
                return;
            CodeEditor.Register(new SeeScriptEditor());
            EditorApplication.delayCall += () => loadingDomain = false;
        }

        public CodeEditor.Installation[] Installations => KnownPaths()
            .Where(path => File.Exists(Executable(path)))
            .Select(path => new CodeEditor.Installation { Name = "See", Path = path }).ToArray();

        private static IEnumerable<string> KnownPaths()
        {
            switch (Application.platform)
            {
                case RuntimePlatform.OSXEditor:
                    yield return "/Applications/See.app";
                    yield return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.Personal), "Applications/See.app");
                    break;
                case RuntimePlatform.WindowsEditor:
                    yield return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "Programs", "See", "See.exe");
                    yield return Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.ProgramFiles), "See", "See.exe");
                    break;
            }
        }

        private static string Executable(string path) => path.EndsWith(".app", StringComparison.OrdinalIgnoreCase)
            ? Path.Combine(path, "Contents", "MacOS", "See") : path;

        public bool TryGetInstallationForPath(string path, out CodeEditor.Installation installation)
        {
            installation = default;
            if (string.IsNullOrEmpty(path) || !Path.IsPathRooted(path))
                return false;
            path = path.TrimEnd(Path.DirectorySeparatorChar, Path.AltDirectorySeparatorChar);
            var name = Path.GetFileName(path);
            if (!string.Equals(name, "See.app", StringComparison.OrdinalIgnoreCase) &&
                !string.Equals(name, "See.exe", StringComparison.OrdinalIgnoreCase) &&
                !string.Equals(name, "see", StringComparison.OrdinalIgnoreCase))
                return false;
            if (!File.Exists(Executable(path)))
                return false;
            installation = new CodeEditor.Installation { Name = "See", Path = path };
            return true;
        }

        public void Initialize(string editorInstallationPath)
        {
            editorPath = editorInstallationPath;
            // Register can reinitialize the selected editor on every script domain reload.
            if (loadingDomain && SessionState.GetString(LastConfiguration, "") == Configuration && Generator.SolutionExists())
                return;
            EditorApplication.delayCall -= SyncAfterSelection;
            EditorApplication.delayCall += SyncAfterSelection;
        }

        private void SyncAfterSelection()
        {
            if (CodeEditor.Editor.CurrentCodeEditor == this)
                SyncAll();
        }

        public void SyncAll()
        {
            EditorApplication.delayCall -= SyncAfterSelection;
            // A new provider reads the current package flags and drops the upstream package lookup cache.
            generator = SeeProjectFiles.Create(Root);
            SeeFrameworkReferences.Generate(generator.Sync);
            SessionState.SetString(LastConfiguration, Configuration);
        }

        public void SyncIfNeeded(string[] addedFiles, string[] deletedFiles, string[] movedFiles,
            string[] movedFromFiles, string[] importedFiles)
        {
            var changed = addedFiles.Concat(deletedFiles).Concat(movedFiles).Concat(movedFromFiles);
            if (changed.Any(AffectsProject) || importedFiles.Any(AffectsAssembly) || !Generator.SolutionExists())
            {
                SyncAll();
                return;
            }

            // Unity can report files created outside the Editor only as imports.
            // The upstream incremental generator needs those paths in its affected set.
            var imported = importedFiles.Where(IsEditorFile).ToList();
            if (imported.Count > 0)
                SeeFrameworkReferences.Generate(() => Generator.SyncIfNeeded(imported, Array.Empty<string>()));
        }

        private static bool AffectsAssembly(string path)
        {
            switch (Path.GetExtension(path).ToLowerInvariant())
            {
                case ".asmdef": case ".asmref": case ".rsp": case ".dll": return true;
                default: return path == "Packages/manifest.json" || path == "Packages/packages-lock.json" ||
                    (path.StartsWith("Packages/", StringComparison.Ordinal) && Path.GetFileName(path) == "package.json");
            }
        }

        private static bool AffectsProject(string path) => !Path.HasExtension(path) || Directory.Exists(path) ||
            IsEditorFile(path) || AffectsAssembly(path);

        private static bool IsEditorFile(string path)
        {
            var extension = Path.GetExtension(path).TrimStart('.');
            switch (extension.ToLowerInvariant())
            {
                case "cs": case "asmdef": case "asmref": case "rsp": return true;
                default: return EditorSettings.projectGenerationBuiltinExtensions.Contains(extension, StringComparer.OrdinalIgnoreCase) ||
                    EditorSettings.projectGenerationUserExtensions.Contains(extension, StringComparer.OrdinalIgnoreCase);
            }
        }

        public void OnGUI()
        {
            if (GUILayout.Button("Regenerate project files"))
                SyncAll();
        }

        public bool OpenProject(string path, int line, int column)
        {
            try
            {
                var root = Root;
                string file = null;
                if (!string.IsNullOrEmpty(path))
                {
                    var resolved = SeeProjectFiles.PhysicalPath(root, path);
                    if (!string.Equals(resolved.TrimEnd(Path.DirectorySeparatorChar), root, SeeProjectFiles.PathComparison))
                    {
                        if (!IsEditorFile(resolved) || !File.Exists(resolved))
                            return false;
                        file = resolved;
                    }
                }

                if (!Generator.SolutionExists())
                    SyncAll();
                var executable = Executable(editorPath ?? CodeEditor.CurrentEditorPath);
                using (var process = Process.Start(SeeLaunch.BuildStartInfo(executable, root, file, line, column)))
                    return process != null;
            }
            catch (Exception error)
            {
                Debug.LogError($"Could not open See: {error.Message}");
                return false;
            }
        }
    }
}
