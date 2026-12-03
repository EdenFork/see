using System;
using System.IO;
using System.Linq;
using System.Xml.Linq;
using See.Unity.Editor;

// Inputs: a legacy Unity project to copy, a real Mono reference directory, an output directory.
internal static class FrameworkProbe
{
    public static void Main(string[] args)
    {
        var input = File.ReadAllText(args[0]);
        var result = SeeFrameworkReferences.Apply(input, args[1]);
        var document = XDocument.Parse(result);
        var property = document.Descendants().Single(e => e.Name.LocalName == "FrameworkPathOverride");
        Require(property.Attribute("Condition") != null, "missing MSBuild condition");
        Require(SeeFrameworkReferences.Apply(result, args[1]) == result, "duplicate property");
        Require(SeeFrameworkReferences.Apply(input, null) == input, "changed inactive editor");
        Require(SeeFrameworkReferences.Apply(input.Replace("v4.7.1", "v4.8"), args[1]) == input.Replace("v4.7.1", "v4.8"), "changed a different framework");
        var custom = input.Replace("</TargetFrameworkVersion>", "</TargetFrameworkVersion><FrameworkPathOverride>/team/refs</FrameworkPathOverride>");
        Require(SeeFrameworkReferences.Apply(custom, args[1]) == custom, "changed a team override");
        File.WriteAllText(Path.Combine(args[2], "SeeFrameworkProbe.csproj"), result);
        Console.WriteLine("Framework property, editor scope, version, user setting and idempotence passed");
    }

    private static void Require(bool ok, string message)
    {
        if (!ok) throw new Exception(message);
    }
}
