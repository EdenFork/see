package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"

	"see/internal/config"
	"see/internal/langserver"
	"see/internal/lsp"
)

func TestSwiftProjectOpeningAndTrust(t *testing.T) {
	root := writeTree(t, map[string]string{
		"App/Demo.xcodeproj/project.pbxproj": "", "App/Sources/Main.swift": "print(1)",
	})
	dir := filepath.Join(root, "App")
	project := filepath.Join(dir, "Demo.xcodeproj")
	h := newHarness(t, "")
	h.a.openCLIPath(project)
	if h.a.root != dir || h.a.cfg.LastWorkspace != dir {
		t.Fatalf("opening %s set root %q, last workspace %q", project, h.a.root, h.a.cfg.LastWorkspace)
	}
	picker := newHarness(t, "")
	picker.host.pickFile = func() (string, error) { return project, nil }
	picker.a.openFileDialog()
	picker.settle(func() bool { return picker.a.root == dir })
	outer := newHarness(t, root)
	windows := []*projectWindow{{app: outer.a}, {app: h.a}}
	if projectHolding(windows[:1], project) != nil || projectHolding(windows, project) != windows[1] {
		t.Fatal("opening an Xcode project must reuse its own directory's window")
	}
	m := h.a.serverFor("Main.SWIFT")
	if m == nil || m.Name() != "sourcekit-lsp" || h.a.serverFor(project) != nil {
		t.Fatal("expected SourceKit-LSP to handle Swift source files")
	}
	h.open("Sources/Main.swift")
	h.settle(func() bool { return h.a.trustAsk })
	if state, _ := m.Status(); state != langserver.Off {
		t.Fatalf("SourceKit-LSP started before trust: %v", state)
	}
	for _, spec := range []config.LSPConfig{
		{Name: "override", Command: []string{"override"}, Languages: []string{"swift"}},
		{Name: "override", Command: []string{"override"}, Extensions: []string{".swift"}},
	} {
		h := newHarnessWithConfig(t, dir, &config.Config{LSP: []config.LSPConfig{spec}})
		if s := h.a.serverFor("Main.swift"); s == nil || s.Name() != "override" || len(h.a.customLSPs) != 1 {
			t.Fatalf("Swift override ignored: %+v", spec)
		}
	}
}

func TestSwiftBuildConfigChangeRestartsSourceKitLSP(t *testing.T) {
	root := writeTree(t, map[string]string{
		"Demo.xcodeproj/project.pbxproj": "",
		"Sources/Main.swift":             "import AppKitSupport\n",
	})
	h := newHarness(t, root)
	idx := h.a.swiftServerIndex()
	if idx < 0 {
		t.Fatal("expected built-in sourcekit-lsp")
	}
	h.a.customLSPs[idx].Stop()
	fakeSwift := langserver.New(langserver.Options{
		Name: "sourcekit-lsp", Root: root,
		Start: func(context.Context, string, []lsp.WorkspaceFolder, func(error)) (langserver.Client, error) {
			return h.fc, nil
		},
	})
	h.a.customLSPs[idx] = fakeSwift
	h.a.cfg.Trust(root)
	d := h.open("Sources/Main.swift")
	h.settle(func() bool {
		st, _ := fakeSwift.Status()
		return st == langserver.Ready && d.buf != nil
	})
	d.diagnostics = []editor.Diagnostic{{Message: "No such module 'AppKitSupport'"}}
	if err := os.WriteFile(filepath.Join(root, "buildServer.json"), []byte(`{"name":"bsp"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h.a.applyEventsAt(root, []mygo.FileEvent{{Op: mygo.FileCreate, Path: "buildServer.json"}})
	if h.a.customLSPs[idx] == fakeSwift {
		t.Fatal("expected buildServer.json creation to restart SourceKit-LSP")
	}
	if len(d.diagnostics) != 0 {
		t.Fatalf("expected stale diagnostics cleared on restart, got %+v", d.diagnostics)
	}
	h.a.customLSPs[idx].Stop()
}

func TestRealXcodeProjectOutOfTreeCompDB(t *testing.T) {
	if os.Getenv("SEE_TEST_SWIFT") == "" {
		t.Skip("set SEE_TEST_SWIFT to exercise the installed Swift and Xcode toolchains")
	}
	if _, err := exec.LookPath("xcodegen"); err != nil {
		t.Skip("xcodegen not installed")
	}
	root := writeTree(t, map[string]string{
		"App/project.yml":            "name: Demo\ntargets:\n  Demo:\n    type: tool\n    platform: macOS\n    sources: [Sources]\n    settings:\n      SWIFT_ACTIVE_COMPILATION_CONDITIONS: FROM_XCODE\n",
		"App/Sources/main.swift":     "print(greeting())\n",
		"App/Sources/Greeting.swift": "#if FROM_XCODE\nfunc greeting() -> String { \"hello\" }\n#endif\n",
	})
	dir := filepath.Join(root, "App")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	run("xcodegen", "generate")
	derivedData := filepath.Join(dir, "build", "DerivedData")
	run("xcodebuild", "-project", "Demo.xcodeproj", "-scheme", "Demo", "-derivedDataPath", derivedData,
		"COMPILER_INDEX_STORE_ENABLE=YES", "build")
	t.Run("bundle", func(t *testing.T) {
		checkSwiftDefinition(t, filepath.Join(dir, "Demo.xcodeproj"), "Sources/main.swift")
	})
	t.Run("repository", func(t *testing.T) {
		checkSwiftDefinition(t, root, "App/Sources/main.swift")
	})
	// Ensure See wrote no buildServer.json or compile_commands.json into the project.
	for _, forbidden := range []string{
		filepath.Join(root, "buildServer.json"),
		filepath.Join(dir, "buildServer.json"),
		filepath.Join(root, "compile_commands.json"),
		filepath.Join(dir, "compile_commands.json"),
	} {
		if _, err := os.Stat(forbidden); err == nil {
			t.Fatalf("unexpected file written into workspace: %s", forbidden)
		}
	}
}

func TestRealSwiftPackageDefinition(t *testing.T) {
	if os.Getenv("SEE_TEST_SWIFT") == "" {
		t.Skip("set SEE_TEST_SWIFT to exercise the installed Swift toolchain")
	}
	root := writeTree(t, map[string]string{
		"Lib/Package.swift":              "// swift-tools-version: 5.9\nimport PackageDescription\nlet package = Package(name: \"Lib\", targets: [.target(name: \"Lib\")])\n",
		"Lib/Sources/Lib/Caller.swift":   "func call() -> String { greeting() }\n",
		"Lib/Sources/Lib/Greeting.swift": "func greeting() -> String { \"hello\" }\n",
	})
	checkSwiftDefinition(t, root, "Lib/Sources/Lib/Caller.swift")
}

func TestRealXcodeProjectDefinition(t *testing.T) {
	bridge := os.Getenv("SEE_TEST_XCODE_BUILD_SERVER")
	if bridge == "" {
		t.Skip("set SEE_TEST_XCODE_BUILD_SERVER to xcode-build-server; also requires Xcode and XcodeGen")
	}
	root := writeTree(t, map[string]string{
		"App/project.yml":            "name: Demo\ntargets:\n  Demo:\n    type: tool\n    platform: macOS\n    sources: [Sources]\n    settings:\n      SWIFT_ACTIVE_COMPILATION_CONDITIONS: FROM_XCODE\n",
		"App/Sources/main.swift":     "print(greeting())\n",
		"App/Sources/Greeting.swift": "#if FROM_XCODE\nfunc greeting() -> String { \"hello\" }\n#endif\n",
	})
	dir := filepath.Join(root, "App")
	run := func(name string, args ...string) {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	run("xcodegen", "generate")
	buildDir := t.TempDir()
	derivedData := filepath.Join(buildDir, "DerivedData")
	run("xcodebuild", "-project", "Demo.xcodeproj", "-scheme", "Demo", "-derivedDataPath", derivedData,
		"-resultBundlePath", filepath.Join(buildDir, "Build.xcresult"), "COMPILER_INDEX_STORE_ENABLE=YES", "build")
	run(bridge, "config", "-workspace", filepath.Join(dir, "Demo.xcodeproj", "project.xcworkspace"),
		"-scheme", "Demo", "--build_root", derivedData)
	t.Run("bundle", func(t *testing.T) {
		checkSwiftDefinition(t, filepath.Join(dir, "Demo.xcodeproj"), "Sources/main.swift")
	})
	t.Run("repository", func(t *testing.T) {
		checkSwiftDefinition(t, root, "App/Sources/main.swift")
	})
}

func checkSwiftDefinition(t *testing.T, workspace, caller string) {
	t.Helper()
	h := newHarness(t, workspace)
	h.a.cfg.Trust(h.a.root)
	defer h.a.serverFor(caller).StopWait(5 * time.Second)
	d := h.open(caller)
	want := filepath.Join(filepath.Dir(d.path), "Greeting.swift")
	offset := strings.Index(d.buf.String(), "greeting")
	h.a.activeEditor().GoTo(d.buf.Pos(offset))
	// A freshly opened package may still be indexing on the first request.
	deadline := time.Now().Add(time.Minute)
	for time.Now().Before(deadline) {
		h.tt.Key(0, ui.KeyF12)
		h.tt.Frame()
		h.settleWithin(30*time.Second, func() bool { return !h.a.finding })
		if h.a.activePath() == want {
			h.settle(func() bool { return h.a.activeEditor() != nil && !h.a.docs[want].loading })
			if got := h.a.activeEditor().Cursor(); got != strings.Index(h.a.docs[want].buf.String(), "greeting") {
				t.Fatalf("definition landed at offset %d in %s", got, want)
			}
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatalf("definition opened %q, want %q; feedback=%v", h.a.activePath(), want, h.feedbackTexts())
}
