package languages

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"see/internal/langserver"
	"see/internal/lsp"
	"see/internal/shellpath"
	"see/internal/uri"
)

var ErrNoCSharpLS = errors.New("csharp-ls is not installed")

func IsCSharp(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".cs")
}

func FindCSharpLS(root string) (string, error) {
	if p := os.Getenv("SEE_CSHARP_LS"); p != "" {
		if err, denied := validateCandidate(root, p); denied {
			return "", err
		} else if err == nil {
			if exe, err := exec.LookPath(p); err == nil {
				return exe, nil
			}
		}
		return "", ErrNoCSharpLS
	}
	home := os.Getenv("DOTNET_CLI_HOME")
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	for _, candidate := range []string{"csharp-ls", filepath.Join(home, ".dotnet", "tools", "csharp-ls")} {
		if p, err := exec.LookPath(candidate); err == nil {
			if err, _ := validateCandidate(root, p); err == nil {
				return p, nil
			}
		}
	}
	return "", ErrNoCSharpLS
}

// Homebrew's dotnet wrapper sets DOTNET_ROOT only for its own child.
// Global tool shims started directly need that same runtime directory.
func csharpRuntimeEnv(root string) []string {
	if runtime.GOOS != "darwin" || os.Getenv("DOTNET_ROOT") != "" {
		return nil
	}
	dotnet, err := exec.LookPath("dotnet")
	if err != nil {
		return nil
	}
	if err, _ := validateCandidate(root, dotnet); err != nil {
		return nil
	}
	wrapper, err := filepath.EvalSymlinks(dotnet)
	if err != nil {
		return nil
	}
	runtimeDir := filepath.Join(filepath.Dir(wrapper), "..", "libexec")
	if err, _ := validateCandidate(root, filepath.Join(runtimeDir, "dotnet")); err != nil {
		return nil
	}
	return []string{"DOTNET_ROOT=" + runtimeDir}
}

func NewCSharpServer(root string, folders []lsp.WorkspaceFolder, onState func(langserver.State, error), onDiagnostics langserver.DiagnosticsHandler, logf func(string, ...any)) *langserver.Server {
	return langserver.New(langserver.Options{
		Name: "csharp-ls", Root: root, Folders: folders,
		Language: func(string) string { return "csharp" },
		OnState:  onState, OnDiagnostics: onDiagnostics, Logf: logf,
		Start: func(ctx context.Context, root string, folders []lsp.WorkspaceFolder, onExit func(error)) (langserver.Client, error) {
			if err := shellpath.Wait(ctx); err != nil {
				return nil, err
			}
			p, err := FindCSharpLS(root)
			if err != nil {
				return nil, err
			}
			return lsp.Start(ctx, p, nil, lsp.Options{
				RootPath: root, RootURI: uri.FromPath(root), WorkspaceFolders: folders,
				ServerID: "csharp-ls", Name: filepath.Base(root), Env: csharpRuntimeEnv(root), Logf: logf, OnExit: onExit,
			})
		},
		Recover: func(err error) bool {
			if !errors.Is(err, ErrNoCSharpLS) {
				return false
			}
			_, err = FindCSharpLS(root)
			return err == nil
		},
	})
}
