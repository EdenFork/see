package languages

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"see/internal/workspace"
)

// XcodeProject describes an Xcode project or workspace bundle discovered in a workspace.
type XcodeProject struct {
	Dir            string
	BundlePath     string
	Kind           string // "workspace" or "project"
	Name           string
	HasBuildServer bool
}

// CompileCommand is one entry in a JSON compilation database (compile_commands.json).
type CompileCommand struct {
	Directory string   `json:"directory"`
	File      string   `json:"file"`
	Arguments []string `json:"arguments"`
}

const (
	maxXcodeActivityLogBytes = 64 << 20
	maxXcodeActivityLogs     = 20
	xcodeCompDBFormatVersion = "v1"
)

// IsSwift reports whether path is a Swift source file.
func IsSwift(path string) bool {
	return strings.EqualFold(filepath.Ext(path), ".swift")
}

// IsSwiftBuildConfig reports whether path is a BSP configuration file whose
// changes affect SourceKit-LSP workspace resolution.
func IsSwiftBuildConfig(path string) bool {
	clean := filepath.Clean(path)
	base := filepath.Base(clean)
	if base == "buildServer.json" {
		return true
	}
	return filepath.Base(filepath.Dir(clean)) == ".bsp" && strings.EqualFold(filepath.Ext(base), ".json")
}

// HasBuildServerConfig reports whether dir contains buildServer.json or .bsp/*.json.
func HasBuildServerConfig(dir string) bool {
	if isRegularFile(filepath.Join(dir, "buildServer.json")) {
		return true
	}
	entries, err := os.ReadDir(filepath.Join(dir, ".bsp"))
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".json") {
			continue
		}
		if isRegularFile(filepath.Join(dir, ".bsp", entry.Name())) {
			return true
		}
	}
	return false
}

// FindXcodeProjectsInWorkspace finds Xcode projects or workspaces at root or
// one visible directory below it.
func FindXcodeProjectsInWorkspace(root string) []*XcodeProject {
	if root == "" {
		return nil
	}
	cleanRoot := filepath.Clean(root)
	rootHasBSP := HasBuildServerConfig(cleanRoot)
	var out []*XcodeProject
	if proj := xcodeProjectInDir(cleanRoot); proj != nil {
		proj.HasBuildServer = rootHasBSP
		out = append(out, proj)
		return out
	}
	entries, err := os.ReadDir(cleanRoot)
	if err != nil {
		return nil
	}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") || workspace.Ignored(entry.Name()) {
			continue
		}
		dir := filepath.Join(cleanRoot, entry.Name())
		proj := xcodeProjectInDir(dir)
		if proj == nil {
			continue
		}
		proj.HasBuildServer = rootHasBSP || HasBuildServerConfig(dir)
		out = append(out, proj)
	}
	return out
}

func xcodeProjectInDir(dir string) *XcodeProject {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var workspaces, projects []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		full := filepath.Join(dir, name)
		switch strings.ToLower(filepath.Ext(name)) {
		case ".xcworkspace":
			if isRegularFile(filepath.Join(full, "contents.xcworkspacedata")) {
				workspaces = append(workspaces, full)
			}
		case ".xcodeproj":
			if isRegularFile(filepath.Join(full, "project.pbxproj")) {
				projects = append(projects, full)
			}
		}
	}
	dirName := filepath.Base(dir)
	if len(workspaces) > 0 {
		chosen := pickPreferredBundle(workspaces, dirName)
		return &XcodeProject{
			Dir:        dir,
			BundlePath: chosen,
			Kind:       "workspace",
			Name:       bundleStem(chosen),
		}
	}
	if len(projects) > 0 {
		chosen := pickPreferredBundle(projects, dirName)
		return &XcodeProject{
			Dir:        dir,
			BundlePath: chosen,
			Kind:       "project",
			Name:       bundleStem(chosen),
		}
	}
	return nil
}

func pickPreferredBundle(paths []string, dirName string) string {
	slices.Sort(paths)
	for _, p := range paths {
		if strings.EqualFold(bundleStem(p), dirName) {
			return p
		}
	}
	return paths[0]
}

func bundleStem(p string) string {
	base := filepath.Base(p)
	return strings.TrimSuffix(base, filepath.Ext(base))
}

func isRegularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// DiscoverXcodeDerivedData locates the freshest DerivedData folder belonging to
// project across both project-local build folders (such as build/DerivedData)
// and Xcode's global DerivedData root.
func DiscoverXcodeDerivedData(project *XcodeProject, globalDerivedDataRoot string) (path string, hasBuildLogs bool) {
	if project == nil || project.Dir == "" {
		return "", false
	}
	if globalDerivedDataRoot == "" {
		if home, err := os.UserHomeDir(); err == nil {
			globalDerivedDataRoot = filepath.Join(home, "Library", "Developer", "Xcode", "DerivedData")
		}
	}
	type candidate struct {
		dir      string
		local    bool
		explicit bool
		hasLogs  bool
		modTime  time.Time
	}
	var candidates []candidate
	seen := map[string]bool{}
	consider := func(dir string, local bool) {
		clean := filepath.Clean(dir)
		if seen[clean] {
			return
		}
		fi, err := os.Stat(clean)
		if err != nil || !fi.IsDir() {
			return
		}
		seen[clean] = true
		wsPath, hasPlist := readDerivedDataWorkspacePath(filepath.Join(clean, "info.plist"))
		matched := hasPlist && pathsReferToSameXcodeBundle(wsPath, project)
		if hasPlist && !matched {
			return
		}
		if !local && !matched {
			return
		}
		hasLogs, modTime := derivedDataFreshness(clean)
		if !hasLogs && !hasPlist {
			if _, err := os.Stat(filepath.Join(clean, "Build")); err != nil {
				return
			}
		}
		if modTime.IsZero() {
			modTime = fi.ModTime()
		}
		candidates = append(candidates, candidate{
			dir:      clean,
			local:    local,
			explicit: matched,
			hasLogs:  hasLogs,
			modTime:  modTime,
		})
	}
	for _, rel := range []string{
		filepath.Join("build", "DerivedData"),
		filepath.Join(".build", "DerivedData"),
		"DerivedData",
	} {
		consider(filepath.Join(project.Dir, rel), true)
	}
	if entries, err := os.ReadDir(filepath.Join(project.Dir, "build")); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if strings.Contains(strings.ToLower(entry.Name()), "deriveddata") {
				consider(filepath.Join(project.Dir, "build", entry.Name()), true)
			}
		}
	}
	if globalDerivedDataRoot != "" && project.Name != "" {
		prefix := strings.ToLower(project.Name) + "-"
		if entries, err := os.ReadDir(globalDerivedDataRoot); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() {
					continue
				}
				if strings.HasPrefix(strings.ToLower(entry.Name()), prefix) {
					consider(filepath.Join(globalDerivedDataRoot, entry.Name()), false)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return "", false
	}
	slices.SortFunc(candidates, func(a, b candidate) int {
		if a.hasLogs != b.hasLogs {
			if a.hasLogs {
				return -1
			}
			return 1
		}
		if a.explicit != b.explicit {
			if a.explicit {
				return -1
			}
			return 1
		}
		if !a.modTime.Equal(b.modTime) {
			if a.modTime.After(b.modTime) {
				return -1
			}
			return 1
		}
		return strings.Compare(a.dir, b.dir)
	})
	best := candidates[0]
	return best.dir, best.hasLogs
}

func readDerivedDataWorkspacePath(plistPath string) (string, bool) {
	data, err := os.ReadFile(plistPath)
	if err != nil {
		return "", false
	}
	dec := xml.NewDecoder(strings.NewReader(string(data)))
	expectValue := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return "", false
		}
		start, ok := tok.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			var key string
			if err := dec.DecodeElement(&key, &start); err != nil {
				return "", false
			}
			expectValue = key == "WorkspacePath"
		case "string":
			if expectValue {
				var value string
				if err := dec.DecodeElement(&value, &start); err != nil {
					return "", false
				}
				return strings.TrimSpace(value), value != ""
			}
		default:
			expectValue = false
		}
	}
}

func pathsReferToSameXcodeBundle(plistWorkspace string, project *XcodeProject) bool {
	if plistWorkspace == "" || project == nil {
		return false
	}
	norm := func(p string) string {
		clean := filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(clean); err == nil {
			clean = real
		}
		return clean
	}
	got := norm(plistWorkspace)
	want := norm(project.BundlePath)
	if workspace.FoldEqual(got, want) {
		return true
	}
	if project.Kind == "project" {
		embedded := norm(filepath.Join(project.BundlePath, "project.xcworkspace"))
		if workspace.FoldEqual(got, embedded) {
			return true
		}
	}
	return false
}

func derivedDataFreshness(dir string) (hasLogs bool, newest time.Time) {
	logsDir := filepath.Join(dir, "Logs", "Build")
	if entries, err := os.ReadDir(logsDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !strings.EqualFold(filepath.Ext(name), ".xcactivitylog") && name != "LogStoreManifest.plist" {
				continue
			}
			if strings.EqualFold(filepath.Ext(name), ".xcactivitylog") {
				hasLogs = true
			}
			if info, err := entry.Info(); err == nil && info.ModTime().After(newest) {
				newest = info.ModTime()
			}
		}
	}
	if newest.IsZero() {
		if info, err := os.Stat(filepath.Join(dir, "Build")); err == nil {
			newest = info.ModTime()
		}
	}
	return hasLogs, newest
}

type activityLogFile struct {
	path    string
	name    string
	size    int64
	modTime time.Time
}

func listXcodeActivityLogs(derivedDataDir string) []activityLogFile {
	logsDir := filepath.Join(derivedDataDir, "Logs", "Build")
	entries, err := os.ReadDir(logsDir)
	if err != nil {
		return nil
	}
	var out []activityLogFile
	for _, entry := range entries {
		if entry.IsDir() || !strings.EqualFold(filepath.Ext(entry.Name()), ".xcactivitylog") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, activityLogFile{
			path:    filepath.Join(logsDir, entry.Name()),
			name:    entry.Name(),
			size:    info.Size(),
			modTime: info.ModTime(),
		})
	}
	slices.SortFunc(out, func(a, b activityLogFile) int {
		if !a.modTime.Equal(b.modTime) {
			if a.modTime.After(b.modTime) {
				return -1
			}
			return 1
		}
		return strings.Compare(b.name, a.name)
	})
	if len(out) > maxXcodeActivityLogs {
		out = out[:maxXcodeActivityLogs]
	}
	return out
}

func derivedDataIndexStore(derivedDataDir string) string {
	for _, rel := range []string{
		filepath.Join("Index.noindex", "DataStore"),
		filepath.Join("Index", "DataStore"),
	} {
		p := filepath.Join(derivedDataDir, rel)
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			return p
		}
	}
	return ""
}

// ExtractXcodeSwiftCompileCommands parses recent Xcode build activity logs in
// derivedDataDir and returns per-file compile_commands.json entries for Swift
// targets, without writing any files into the project directory.
func ExtractXcodeSwiftCompileCommands(derivedDataDir, projectDir string) ([]CompileCommand, error) {
	logs := listXcodeActivityLogs(derivedDataDir)
	if len(logs) == 0 {
		return nil, nil
	}
	indexStore := derivedDataIndexStore(derivedDataDir)
	seenFiles := map[string]bool{}
	var commands []CompileCommand
	for _, logFile := range logs {
		raw, err := readActivityLog(logFile.path)
		if err != nil {
			continue
		}
		parseSwiftDriverCommands(raw, projectDir, indexStore, seenFiles, &commands)
	}
	return commands, nil
}

func readActivityLog(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	return io.ReadAll(io.LimitReader(gr, maxXcodeActivityLogBytes))
}

var swiftDriverMarker = []byte("builtin-SwiftDriver -- ")

func parseSwiftDriverCommands(raw []byte, defaultDir, indexStore string, seenFiles map[string]bool, out *[]CompileCommand) {
	offset := 0
	for offset < len(raw) {
		idx := bytes.Index(raw[offset:], swiftDriverMarker)
		if idx < 0 {
			return
		}
		start := offset + idx + len(swiftDriverMarker)
		end := bytes.IndexAny(raw[start:], "\r\n")
		var line []byte
		if end < 0 {
			line = raw[start:]
			offset = len(raw)
		} else {
			line = raw[start : start+end]
			offset = start + end + 1
		}
		args := splitShellWords(string(line))
		if len(args) < 2 || !strings.HasSuffix(filepath.Base(args[0]), "swiftc") {
			continue
		}
		workDir := defaultDir
		hasIndexStore := false
		var files []string
		expanded := make([]string, 0, len(args))
		for i := 0; i < len(args); i++ {
			a := args[i]
			if a == "-working-directory" && i+1 < len(args) {
				workDir = args[i+1]
			}
			if a == "-index-store-path" {
				hasIndexStore = true
			}
			if strings.HasPrefix(a, "@") && strings.HasSuffix(a, ".SwiftFileList") {
				listFiles := readSwiftFileList(a[1:])
				if len(listFiles) > 0 {
					files = append(files, listFiles...)
					expanded = append(expanded, listFiles...)
					continue
				}
			}
			expanded = append(expanded, a)
			if isSwiftSourceArg(args, i) {
				files = append(files, a)
			}
		}
		if len(files) == 0 {
			continue
		}
		if !hasIndexStore && indexStore != "" {
			expanded = append(expanded, "-index-store-path", indexStore)
		}
		for _, f := range files {
			clean := filepath.Clean(f)
			if !filepath.IsAbs(clean) && workDir != "" {
				clean = filepath.Join(workDir, clean)
			}
			if seenFiles[clean] {
				continue
			}
			seenFiles[clean] = true
			*out = append(*out, CompileCommand{
				Directory: workDir,
				File:      clean,
				Arguments: expanded,
			})
		}
	}
}

func isSwiftSourceArg(args []string, i int) bool {
	if i == 0 || !strings.EqualFold(filepath.Ext(args[i]), ".swift") {
		return false
	}
	if strings.HasPrefix(args[i], "-") {
		return false
	}
	prev := args[i-1]
	// Exclude flag values such as -o or -emit-*-path.
	switch prev {
	case "-o", "-output-file-map", "-module-name", "-sdk", "-working-directory", "-index-store-path":
		return false
	}
	return !strings.HasPrefix(prev, "-emit-")
}

func readSwiftFileList(path string) []string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		words := splitShellWords(line)
		if len(words) > 0 && words[0] != "" {
			out = append(out, words[0])
		}
	}
	return out
}

// splitShellWords tokenizes an Xcode activity log command line using POSIX
// single-quote, double-quote, and backslash-escape rules.
func splitShellWords(s string) []string {
	var words []string
	var cur strings.Builder
	inToken := false
	quote := byte(0)
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case quote == '\'':
			if ch == '\'' {
				quote = 0
			} else {
				cur.WriteByte(ch)
			}
		case quote == '"':
			if ch == '"' {
				quote = 0
			} else if ch == '\\' && i+1 < len(s) {
				next := s[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					cur.WriteByte(next)
					i++
				} else {
					cur.WriteByte(ch)
				}
			} else {
				cur.WriteByte(ch)
			}
		case ch == '\'' || ch == '"':
			quote = ch
			inToken = true
		case ch == '\\':
			inToken = true
			if i+1 < len(s) {
				cur.WriteByte(s[i+1])
				i++
			}
		case ch == ' ' || ch == '\t':
			if inToken {
				words = append(words, cur.String())
				cur.Reset()
				inToken = false
			}
		default:
			cur.WriteByte(ch)
			inToken = true
		}
	}
	if inToken {
		words = append(words, cur.String())
	}
	return words
}

// PrepareSourceKitCompilationDB builds or reuses an out-of-tree
// compile_commands.json inside See's cache folder for Xcode projects in root
// that do not already have buildServer.json or .bsp/*.json. It returns search
// paths relative to root suitable for `sourcekit-lsp --compilation-db-search-path`.
func PrepareSourceKitCompilationDB(root string) []string {
	if runtime.GOOS != "darwin" || root == "" {
		return nil
	}
	cacheRoot, err := os.UserCacheDir()
	if err != nil || cacheRoot == "" {
		return nil
	}
	return prepareSourceKitCompilationDB(root, filepath.Join(cacheRoot, "See", "xcode-compdb"), "")
}

func prepareSourceKitCompilationDB(root, cacheBase, globalDerivedDataRoot string) []string {
	projects := FindXcodeProjectsInWorkspace(root)
	if len(projects) == 0 {
		return nil
	}
	var allCommands []CompileCommand
	var fp strings.Builder
	fp.WriteString(xcodeCompDBFormatVersion)
	var candidateDirs []struct {
		project *XcodeProject
		dd      string
		logs    []activityLogFile
	}
	for _, proj := range projects {
		if proj.HasBuildServer {
			continue
		}
		dd, hasLogs := DiscoverXcodeDerivedData(proj, globalDerivedDataRoot)
		if dd == "" || !hasLogs {
			continue
		}
		logs := listXcodeActivityLogs(dd)
		if len(logs) == 0 {
			continue
		}
		candidateDirs = append(candidateDirs, struct {
			project *XcodeProject
			dd      string
			logs    []activityLogFile
		}{proj, dd, logs})
		fmt.Fprintf(&fp, "\n%s|%s", proj.Dir, dd)
		for _, lf := range logs {
			fmt.Fprintf(&fp, "|%s:%d:%d", lf.name, lf.size, lf.modTime.UnixNano())
		}
	}
	if len(candidateDirs) == 0 {
		return nil
	}
	sum := sha256.Sum256([]byte(filepath.Clean(root)))
	outDir := filepath.Join(cacheBase, hex.EncodeToString(sum[:8]))
	compDBPath := filepath.Join(outDir, "compile_commands.json")
	fpPath := filepath.Join(outDir, ".fingerprint")
	fingerprint := fp.String()
	if prev, err := os.ReadFile(fpPath); err != nil || string(prev) != fingerprint || !isRegularFile(compDBPath) {
		seenFiles := map[string]bool{}
		for _, c := range candidateDirs {
			indexStore := derivedDataIndexStore(c.dd)
			for _, lf := range c.logs {
				raw, err := readActivityLog(lf.path)
				if err != nil {
					continue
				}
				parseSwiftDriverCommands(raw, c.project.Dir, indexStore, seenFiles, &allCommands)
			}
		}
		if len(allCommands) == 0 {
			return nil
		}
		if err := os.MkdirAll(outDir, 0o700); err != nil {
			return nil
		}
		payload, err := json.Marshal(allCommands)
		if err != nil {
			return nil
		}
		if err := writeFileAtomic(compDBPath, payload); err != nil {
			return nil
		}
		_ = writeFileAtomic(fpPath, []byte(fingerprint))
	}
	realRoot := resolvePath(root)
	realOutDir := resolvePath(outDir)
	rel, err := filepath.Rel(realRoot, realOutDir)
	if err != nil || rel == "" {
		return nil
	}
	return []string{rel}
}

func resolvePath(p string) string {
	clean := filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		return real
	}
	return clean
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}
