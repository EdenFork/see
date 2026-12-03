package languages

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"see/internal/config"
)

func TestCSharpSolution(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files []string
		want  string
	}{
		{"repository", []string{"client/Game.sln", "client/Game.csproj", ".copies/Game.sln", ".copies/client/Game.sln", "tools/generator/Tools.sln", "build/Cached.sln"}, "client/Game.sln"},
		{"root solution", []string{"Game.slnx", "example/Example.sln"}, "Game.slnx"},
		{"root project", []string{"Game.csproj", "example/Example.sln"}, ""},
		{"sibling solutions", []string{"one/Game.sln", "two/Tools.slnx"}, ""},
		{"multiple root solutions", []string{"Game.sln", "Tools.slnx", "example/Example.sln"}, ""},
		{"loose sources", []string{"scripts/Hello.cs"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for _, file := range tc.files {
				path := filepath.Join(root, file)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want := tc.want
			if want != "" {
				want = filepath.Join(root, want)
			}
			if got := csharpSolution(root); got != want {
				t.Errorf("solution = %q, want %q", got, want)
			}
		})
	}
}

func TestFindCSharpLSGlobalTool(t *testing.T) {
	t.Setenv("SEE_CSHARP_LS", "")
	t.Setenv("PATH", t.TempDir())
	home := t.TempDir()
	t.Setenv("DOTNET_CLI_HOME", home)
	tools := filepath.Join(home, ".dotnet", "tools")
	if err := os.MkdirAll(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(tools, "csharp-ls")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	writeExecutable(t, exe)
	if got, err := FindCSharpLS(t.TempDir()); err != nil || got != exe {
		t.Fatalf("FindCSharpLS = %q, %v; want %q", got, err, exe)
	}
}

func TestConfiguredCSharpLanguage(t *testing.T) {
	for _, tc := range []struct {
		spec config.LSPConfig
		want string
	}{
		{config.LSPConfig{Extensions: []string{".cs"}}, "csharp"},
		{config.LSPConfig{Languages: []string{"csharp"}}, "csharp"},
		{config.LSPConfig{Extensions: []string{".cs"}, Languages: []string{"custom"}}, "custom"},
		{config.LSPConfig{Extensions: []string{".x"}}, ""},
	} {
		if got := ConfiguredLanguage(tc.spec)("Program.CS"); got != tc.want {
			t.Errorf("ConfiguredLanguage(%+v) = %q, want %q", tc.spec, got, tc.want)
		}
	}
}
