using System;
using System.Diagnostics;
using System.Globalization;
using System.IO;
using Unity.CodeEditor;

namespace See.Unity.Editor
{
    internal static class SeeLaunch
    {
        internal static ProcessStartInfo BuildStartInfo(string executable, string root, string file, int line, int column)
        {
            var arguments = "--see-cli " + Quote(root);
            if (file != null)
            {
                var location = string.Format(CultureInfo.InvariantCulture, "{0}:{1}:{2}",
                    file, Math.Max(1, line), Math.Max(1, column));
                arguments = "--see-cli --project " + Quote(root) + " --goto " + Quote(location);
            }

            return new ProcessStartInfo(executable, arguments)
            {
                WorkingDirectory = root,
                UseShellExecute = false,
                CreateNoWindow = true
            };
        }

        private static string Quote(string value)
        {
            if (Path.DirectorySeparatorChar == '\\')
                return CodeEditor.QuoteForProcessStart(value);

            // Mono's Unix argument parser takes a literal apostrophe outside single quotes.
            return "'" + value.Replace("'", "'\\''") + "'";
        }
    }
}
