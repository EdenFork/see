using System;
using System.Diagnostics;
using System.IO;
using System.Linq;
using See.Unity.Editor;

// Run with the Unity Editor's Mono on macOS or Linux. See README for the command.
internal static class LaunchProbe
{
    public static int Main()
    {
        var root = Path.Combine(Path.GetTempPath(), "See 项目 ' \" \\ $HOME");
        var file = Path.Combine(root, "Assets", "a:b ' \" \\`$(x).cs");
        Check(root, file, 17, 23, "--see-cli", "--project", root, "--goto", file + ":17:23");
        Check(root, file, -1, 0, "--see-cli", "--project", root, "--goto", file + ":1:1");
        Check(root, null, -1, -1, "--see-cli", root);
        Console.WriteLine("3 See argv round trips passed");
        return 0;
    }

    private static void Check(string root, string file, int line, int column, params string[] expected)
    {
        // printf prints each raw argv element followed by NUL, without evaluating it.
        var start = SeeLaunch.BuildStartInfo("/usr/bin/printf", root, file, line, column);
        start.Arguments = "'%s\\0' " + start.Arguments;
        start.RedirectStandardOutput = true;
        start.StandardOutputEncoding = System.Text.Encoding.UTF8;
        start.WorkingDirectory = Path.GetTempPath();
        using (var process = Process.Start(start))
        {
            var output = process.StandardOutput.ReadToEnd();
            process.WaitForExit();
            if (process.ExitCode != 0 || !output.Split('\0').SequenceEqual(expected.Concat(new[] { "" })))
                throw new InvalidOperationException("Unexpected argv: " + output.Replace('\0', '|'));
        }
    }
}
