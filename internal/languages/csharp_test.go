package languages

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"see/internal/config"
)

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
