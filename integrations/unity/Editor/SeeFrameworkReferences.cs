using System;
using System.IO;
using System.Security;
using System.Text.RegularExpressions;
using UnityEditor;

namespace See.Unity.Editor
{
    internal sealed class SeeFrameworkReferences : AssetPostprocessor
    {
        [ThreadStatic] private static string referenceDirectory;

        internal static void Generate(Action generate)
        {
            var previous = referenceDirectory;
            var mono = Path.Combine(EditorApplication.applicationContentsPath, "MonoBleedingEdge", "lib", "mono", "4.7.1-api");
            referenceDirectory = Path.DirectorySeparatorChar != '\\' && File.Exists(Path.Combine(mono, "mscorlib.dll")) ? mono : null;
            try { generate(); }
            finally { referenceDirectory = previous; }
        }

        // The VS Code generator compares the result of this hook with the on-disk project.
        private static string OnGeneratedCSProject(string path, string content) => Apply(content, referenceDirectory);

        internal static string Apply(string content, string references)
        {
            // This is the target emitted by com.unity.ide.vscode 1.2.5's legacy project template.
            const string target = "<TargetFrameworkVersion>v4.7.1</TargetFrameworkVersion>";
            if (references == null || content.IndexOf("<FrameworkPathOverride", StringComparison.OrdinalIgnoreCase) >= 0)
                return content;
            var targetIndex = content.IndexOf(target, StringComparison.Ordinal);
            if (targetIndex < 0)
                return content;

            var escapedPath = SecurityElement.Escape(Regex.Replace(references, @"[%$@();'*?]",
                match => "%" + ((int)match.Value[0]).ToString("X2")));
            var condition = "'$(FrameworkPathOverride)' == '' And '$(EnableFrameworkPathOverride)' != 'false'" +
                " And '$(TargetFrameworkVersion)' == 'v4.7.1' And '$(TargetFrameworkProfile)' == ''" +
                " And ('$(TargetFrameworkIdentifier)' == '' Or '$(TargetFrameworkIdentifier)' == '.NETFramework')" +
                " And '$(OS)' != 'Windows_NT' And Exists('" + escapedPath + "/mscorlib.dll')";
            var newline = content.Contains("\r\n") ? "\r\n" : "\n";
            var property = $"{newline}    <FrameworkPathOverride Condition=\"{condition}\">{escapedPath}</FrameworkPathOverride>";
            return content.Insert(targetIndex + target.Length, property);
        }
    }
}
