package languages

import (
	"compress/gzip"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func writeGzipFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	gw := gzip.NewWriter(f)
	if _, err := gw.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestFindXcodeProjectsInWorkspace(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"App/Arise.xcodeproj/project.pbxproj":               "",
		"WithWS/Demo.xcodeproj/project.pbxproj":             "",
		"WithWS/Demo.xcworkspace/contents.xcworkspacedata":  "<Workspace/>",
		"Configured/One.xcodeproj/project.pbxproj":          "",
		"Configured/buildServer.json":                       "{}\n",
		"Packages/Lib/Package.swift":                        "// swift-tools-version: 5.9\n",
	})
	projects := FindXcodeProjectsInWorkspace(root)
	if len(projects) != 3 {
		t.Fatalf("found %d projects, want 3: %+v", len(projects), projects)
	}
	byName := map[string]*XcodeProject{}
	for _, p := range projects {
		byName[p.Name] = p
	}
	if p := byName["Arise"]; p == nil || p.Kind != "project" || p.HasBuildServer {
		t.Fatalf("Arise = %+v", p)
	}
	if p := byName["Demo"]; p == nil || p.Kind != "workspace" || p.HasBuildServer {
		t.Fatalf("Demo = %+v", p)
	}
	if p := byName["One"]; p == nil || !p.HasBuildServer {
		t.Fatalf("One = %+v", p)
	}
}

func TestDiscoverXcodeDerivedData(t *testing.T) {
	root := t.TempDir()
	globalRoot := t.TempDir()
	projBundle := filepath.Join(root, "Arise.xcodeproj")
	plist := func(ws string) string {
		return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<plist version="1.0"><dict>
<key>WorkspacePath</key><string>%s</string>
</dict></plist>`, ws)
	}
	writeFiles(t, root, map[string]string{
		"Arise.xcodeproj/project.pbxproj":                  "",
		"build/DerivedData/info.plist":                     plist(projBundle),
		"build/DerivedData/Logs/Build/recent.xcactivitylog": "log",
	})
	writeFiles(t, globalRoot, map[string]string{
		"Arise-other/info.plist":                     plist("/some/other/Arise.xcodeproj"),
		"Arise-other/Logs/Build/newer.xcactivitylog": "log",
		"Arise-match/info.plist":                     plist(projBundle),
		"Arise-match/Logs/Build/old.xcactivitylog":   "log",
	})
	oldTime := time.Now().Add(-2 * time.Hour)
	recentTime := time.Now().Add(-5 * time.Minute)
	_ = os.Chtimes(filepath.Join(globalRoot, "Arise-match/Logs/Build/old.xcactivitylog"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(root, "build/DerivedData/Logs/Build/recent.xcactivitylog"), recentTime, recentTime)

	projects := FindXcodeProjectsInWorkspace(root)
	if len(projects) != 1 {
		t.Fatalf("projects = %+v", projects)
	}
	got, hasLogs := DiscoverXcodeDerivedData(projects[0], globalRoot)
	want := filepath.Join(root, "build", "DerivedData")
	if got != want || !hasLogs {
		t.Fatalf("DiscoverXcodeDerivedData = (%q, %v), want (%q, true)", got, hasLogs, want)
	}
}

func TestSplitShellWords(t *testing.T) {
	got := splitShellWords(`/usr/bin/swiftc -module-name Arise -default-isolation\=MainActor "/path/with spaces/A.swift" 'single quoted' My\ App/B.swift`)
	want := []string{
		"/usr/bin/swiftc",
		"-module-name",
		"Arise",
		"-default-isolation=MainActor",
		"/path/with spaces/A.swift",
		"single quoted",
		"My App/B.swift",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("splitShellWords =\n%#v\nwant:\n%#v", got, want)
	}
}

func TestPrepareSourceKitCompilationDB(t *testing.T) {
	root := t.TempDir()
	cacheBase := t.TempDir()
	projBundle := filepath.Join(root, "Arise.xcodeproj")
	dd := filepath.Join(root, "build", "DerivedData")
	indexStore := filepath.Join(dd, "Index.noindex", "DataStore")
	appFile := filepath.Join(root, "Arise", "AppDelegate.swift")
	modelFile := filepath.Join(root, "Arise", "AppModel.swift")
	testFile := filepath.Join(root, "AriseTests", "AriseTests.swift")
	appList := filepath.Join(dd, "Build", "Intermediates.noindex", "Arise.SwiftFileList")
	testList := filepath.Join(dd, "Build", "Intermediates.noindex", "AriseTests.SwiftFileList")

	writeFiles(t, root, map[string]string{
		"Arise.xcodeproj/project.pbxproj": "",
		"Arise/AppDelegate.swift":         "import AppKitSupport\n",
		"Arise/AppModel.swift":            "final class AppModel {}\n",
		"AriseTests/AriseTests.swift":     "import XCTest\n",
		"build/DerivedData/info.plist": fmt.Sprintf(
			`<plist><dict><key>WorkspacePath</key><string>%s</string></dict></plist>`, projBundle),
	})
	if err := os.MkdirAll(indexStore, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, root, map[string]string{
		"build/DerivedData/Build/Intermediates.noindex/Arise.SwiftFileList":      fmt.Sprintf("%q\n%q\n", appFile, modelFile),
		"build/DerivedData/Build/Intermediates.noindex/AriseTests.SwiftFileList": fmt.Sprintf("%q\n", testFile),
	})

	// Older log built target Arise; newer log built target AriseTests only.
	olderLog := filepath.Join(dd, "Logs", "Build", "older.xcactivitylog")
	newerLog := filepath.Join(dd, "Logs", "Build", "newer.xcactivitylog")
	writeGzipFile(t, olderLog, fmt.Sprintf(
		"SLF0\r    builtin-SwiftDriver -- /usr/bin/swiftc -module-name Arise -DDEBUG -default-isolation\\=MainActor @%q -working-directory %q\r",
		appList, root))
	writeGzipFile(t, newerLog, fmt.Sprintf(
		"SLF0\r    builtin-SwiftDriver -- /usr/bin/swiftc -module-name AriseTests -DDEBUG @%q -working-directory %q\r",
		testList, root))
	oldTime := time.Now().Add(-10 * time.Minute)
	newTime := time.Now().Add(-1 * time.Minute)
	_ = os.Chtimes(olderLog, oldTime, oldTime)
	_ = os.Chtimes(newerLog, newTime, newTime)

	searchPaths := prepareSourceKitCompilationDB(root, cacheBase, "")
	if len(searchPaths) != 1 {
		t.Fatalf("searchPaths = %v, want 1 path", searchPaths)
	}
	// Verify zero config files were written into the project directory.
	if HasBuildServerConfig(root) || isRegularFile(filepath.Join(root, "compile_commands.json")) {
		t.Fatal("project directory must stay clean with no generated config files")
	}

	compDBPath := filepath.Join(resolvePath(root), searchPaths[0], "compile_commands.json")
	raw, err := os.ReadFile(compDBPath)
	if err != nil {
		t.Fatalf("read generated compile_commands.json: %v", err)
	}
	var cmds []CompileCommand
	if err := json.Unmarshal(raw, &cmds); err != nil {
		t.Fatalf("unmarshal compile_commands.json: %v", err)
	}
	if len(cmds) != 3 {
		t.Fatalf("entries = %d, want 3 (Arise + AriseTests)", len(cmds))
	}
	byFile := map[string]CompileCommand{}
	for _, c := range cmds {
		byFile[c.File] = c
	}
	appCmd, ok := byFile[appFile]
	if !ok {
		t.Fatalf("missing AppDelegate.swift in %+v", byFile)
	}
	if !slices.Contains(appCmd.Arguments, "-default-isolation=MainActor") {
		t.Fatalf("unescaped flag missing: %v", appCmd.Arguments)
	}
	if !slices.Contains(appCmd.Arguments, "-index-store-path") || !slices.Contains(appCmd.Arguments, indexStore) {
		t.Fatalf("index store path not injected: %v", appCmd.Arguments)
	}
	if _, ok := byFile[testFile]; !ok {
		t.Fatalf("missing AriseTests.swift in %+v", byFile)
	}

	// Second call reuses the cached compile_commands.json without error.
	if again := prepareSourceKitCompilationDB(root, cacheBase, ""); !slices.Equal(again, searchPaths) {
		t.Fatalf("cached searchPaths = %v, want %v", again, searchPaths)
	}

	// Once buildServer.json exists, See defers to BSP and skips out-of-tree compdb.
	writeFiles(t, root, map[string]string{"buildServer.json": "{}\n"})
	if skipped := prepareSourceKitCompilationDB(root, cacheBase, ""); len(skipped) != 0 {
		t.Fatalf("expected nil searchPaths when buildServer.json exists, got %v", skipped)
	}
}
