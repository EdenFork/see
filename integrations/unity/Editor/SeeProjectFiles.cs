using System;
using System.IO;
using System.Security;
using System.Text;
using UnityEditor;
using VSCodeEditor;

namespace See.Unity.Editor
{
    internal sealed class SeeProjectFiles : IFileIO
    {
        internal static ProjectGeneration Create(string root)
        {
            // The public generator exposes its configured provider, whose concrete type is internal.
            IGenerator defaults = new ProjectGeneration(root);
            return new ProjectGeneration(root, defaults.AssemblyNameProvider, new SeeProjectFiles(), new ProjectGuids());
        }

        private sealed class ProjectGuids : IGUIDGenerator
        {
            public string ProjectGuid(string project, string assembly) => SolutionGuidGenerator.GuidForProject(project + assembly);
            public string SolutionGuid(string project, string extension) => SolutionGuidGenerator.GuidForSolution(project, extension);
        }

        public bool Exists(string path) => File.Exists(path);
        public string ReadAllText(string path) => File.ReadAllText(path);

        // The upstream generator also requests a .vscode directory and settings file.
        // All See outputs live in the existing project root.
        public void CreateDirectory(string path) { }

        public void WriteAllText(string path, string content)
        {
            var extension = Path.GetExtension(path);
            if (extension == ".sln" || extension == ".csproj")
                File.WriteAllText(path, content, Encoding.UTF8);
        }

        public string EscapedRelativePathFor(string file, string projectDirectory)
        {
            var path = PhysicalPath(projectDirectory, file);
            var prefix = projectDirectory + Path.DirectorySeparatorChar;
            if (path.StartsWith(prefix, PathComparison))
                path = path.Substring(prefix.Length);
            return SecurityElement.Escape(path);
        }

        internal static StringComparison PathComparison => Path.DirectorySeparatorChar == '\\'
            ? StringComparison.OrdinalIgnoreCase : StringComparison.Ordinal;

        internal static string PhysicalPath(string root, string file)
        {
            var path = Path.GetFullPath(Path.Combine(root, file));
            var packages = Path.Combine(root, "Packages") + Path.DirectorySeparatorChar;
            if (!path.StartsWith(packages, PathComparison))
                return path;

            // Unity can send an absolute path containing the virtual Packages/<id> prefix.
            var assetPath = path.Substring(root.Length + 1).Replace(Path.DirectorySeparatorChar, '/');
            var physical = FileUtil.GetPhysicalPath(assetPath);
            return string.IsNullOrEmpty(physical) ? path : Path.GetFullPath(Path.Combine(root, physical));
        }
    }
}
