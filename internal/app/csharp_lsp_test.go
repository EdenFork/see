package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"see/internal/config"
	"see/internal/langserver"
	"see/internal/lsp"
)

func TestCSharpServerRoutingAndTrust(t *testing.T) {
	root := writeTree(t, map[string]string{"Program.cs": "class Program {}\n"})
	h := newHarness(t, root)
	m := h.a.serverFor("Program.CS")
	if m == nil || m.Name() != "csharp-ls" || h.a.serverFor("Project.csproj") != nil {
		t.Fatal("expected the default C# server only for C# source files")
	}
	h.open("Program.cs")
	h.settle(func() bool { return h.a.trustAsk })
	if state, _ := m.Status(); state != langserver.Off {
		t.Fatalf("C# server started before trust: %v", state)
	}
	for _, spec := range []config.LSPConfig{
		{Name: "other", Extensions: []string{"cs"}, Command: []string{"other"}},
		{Name: "other", Languages: []string{"csharp"}, Command: []string{"other"}},
	} {
		h := newHarnessWithConfig(t, root, &config.Config{LSP: []config.LSPConfig{spec}})
		if m := h.a.serverFor("Program.cs"); m == nil || m.Name() != "other" || h.a.csharpLSP != nil {
			t.Fatalf("C# configuration did not override the default: %+v", spec)
		}
	}
}

func TestRealCSharpLS(t *testing.T) {
	if os.Getenv("SEE_CSHARP_LS") == "" {
		t.Skip("set SEE_CSHARP_LS to the csharp-ls executable")
	}
	root := writeTree(t, map[string]string{
		"NuGet.Config": `<configuration><packageSources><clear /></packageSources></configuration>`,
		"Demo.csproj":  `<Project Sdk="Microsoft.NET.Sdk"><PropertyGroup><TargetFramework>net11.0</TargetFramework></PropertyGroup></Project>`,
		"Caller.cs":    "class Caller { public string Read() => Greeting.Message();\n    int Broken() => \"oops\";\n}\n",
		"Greeting.cs":  "class Greeting { public static string Message() => \"Hello\"; }\n",
	})
	h := newHarness(t, root)
	defer h.a.csharpLSP.StopWait(5 * time.Second)
	h.a.cfg.Trust(root)
	d := h.open("Caller.cs")
	offset := strings.Index(d.buf.String(), "Message")
	h.a.goToDefinition(h.a.focus, d, offset)
	target := filepath.Join(root, "Greeting.cs")
	h.settle(func() bool { return !h.a.finding })
	if h.a.activePath() != target {
		t.Fatalf("definition opened %q, want %q; feedback=%v", h.a.activePath(), target, h.feedbackTexts())
	}
	h.settle(func() bool { return h.a.activeEditor() != nil && !h.a.docs[target].loading })
	if want := strings.Index(h.a.docs[target].buf.String(), "Message"); h.a.activeEditor().Cursor() != want {
		t.Fatalf("definition cursor %d, want %d", h.a.activeEditor().Cursor(), want)
	}
	client := h.a.csharpLSP.Current().(*lsp.Client)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	pos := lsp.Position{Character: offset}
	hover, _, err := client.Hover(ctx, d.uri, pos)
	if err != nil || !strings.Contains(hover, "Message") {
		t.Fatalf("hover = %q, err = %v", hover, err)
	}
	completion, err := client.Completion(ctx, d.uri, pos)
	if err != nil || completion == nil || !slices.ContainsFunc(completion.Items, func(item lsp.CompletionItem) bool { return item.Label == "Message" }) {
		t.Fatalf("missing Message completion: %v", err)
	}
	diagnostics, full, err := client.Diagnostics(ctx, d.uri)
	if err != nil || !full || !slices.ContainsFunc(diagnostics, func(d lsp.Diagnostic) bool { return d.Severity == 1 && d.Range.Start.Line == 1 }) {
		t.Fatalf("missing type error on line 2: %+v, %v", diagnostics, err)
	}
	refs, err := client.References(ctx, d.uri, pos)
	if err != nil {
		t.Fatal(err)
	}
	for _, ref := range refs {
		if ref.URI == d.uri && ref.Range.Start == pos {
			return
		}
	}
	t.Fatalf("missing caller in references: %+v", refs)
}
