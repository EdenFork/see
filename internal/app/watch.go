package app

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"

	"see/internal/git"
	"see/internal/workspace"
)

// watchFiles starts a watch; it is mygo.WatchFiles in the app, and a
// test's own in tests.
var watchFiles = func(ctx context.Context, root string, opts mygo.FileWatchOptions) (fileWatcher, error) {
	return mygo.WatchFiles(ctx, root, opts)
}

type fileWatcher interface {
	Next(ctx context.Context) ([]mygo.FileEvent, error)
	Close() error
}

type expandedDirWatch struct {
	cancel context.CancelFunc
}

// maxExpandedDirWatches bounds on-demand non-recursive watches for expanded
// ignored directories so expanding huge trees cannot exhaust OS resources.
const maxExpandedDirWatches = 64

// startWatch follows changes in the workspace in the background. A tree
// too large to watch in full falls back to coarse hints; when watching
// fails altogether, reading still works and Refresh reads again.
func (a *App) startWatch() {
	if watchFiles == nil {
		return
	}
	for _, folder := range a.workspaceFolders {
		a.startWatchFolder(folder.Path)
	}
	a.startWorkspaceFileWatch()
}

func statFileStamp(p string) (fileStamp, bool) {
	if p == "" {
		return fileStamp{}, false
	}
	fi, err := os.Stat(p)
	if err != nil {
		return fileStamp{}, false
	}
	return fileStamp{fi.Size(), fi.ModTime()}, true
}

// startWorkspaceFileWatch follows the workspace file itself. It normally
// lives outside every root, so the folder watches never see VS Code adding
// or removing a member.
func (a *App) startWorkspaceFileWatch() {
	watch := watchFiles
	if watch == nil || !a.isCodeWorkspace() {
		return
	}
	workspaceFile := a.workspaceID
	a.watchers.stopRetry(watchKindWorkspaceFile, workspaceFile)
	if a.workspaceFileCancel != nil {
		a.workspaceFileCancel()
	}
	wsCtx := a.gitCtx()
	ctx, cancel := context.WithCancel(wsCtx)
	a.workspaceFileCancel = cancel
	if stamp, ok := statFileStamp(workspaceFile); ok {
		a.workspaceFileStamp = stamp
	}
	targets := workspaceFileWatchTargets(workspaceFile)
	gen := a.gen
	current := func() bool {
		return a.gen == gen && ctx.Err() == nil && a.isCodeWorkspace() && a.workspaceID == workspaceFile
	}
	ready := 0
	failed := false
	reportFailure := func(err error) {
		a.post.Post(func() {
			if !current() || failed {
				return
			}
			failed = true
			cancel()
			a.logWarnf("workspace watch: %v", err)
			a.watchers.setStatus(watchKindWorkspaceFile, workspaceFile, watchFailed, err)
			if !a.watchers.scheduleRetry(wsCtx, a.post.Post, watchKindWorkspaceFile, workspaceFile, func() {
				if a.gen == gen && a.isCodeWorkspace() && a.workspaceID == workspaceFile {
					a.startWorkspaceFileWatch()
				}
			}) {
				a.watchers.startPolling(wsCtx, a.post.Post, watchKindWorkspaceFile, workspaceFile, func() {
					if a.gen == gen && a.isCodeWorkspace() && a.workspaceID == workspaceFile {
						a.pollWorkspaceFile(workspaceFile, gen)
					}
				})
			}
		})
	}
	for dir, bases := range targets {
		dir, bases := dir, bases
		a.safeGo("app/workspace-file-watch", func() {
			if ctx.Err() != nil {
				return
			}
			w, err := watch(ctx, dir, mygo.FileWatchOptions{})
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
					reportFailure(err)
				}
				return
			}
			a.post.Post(func() {
				if !current() || failed {
					return
				}
				ready++
				if ready >= len(targets) {
					a.watchers.setStatus(watchKindWorkspaceFile, workspaceFile, watchActive, nil)
				}
			})
			defer w.Close()
			for {
				evs, err := w.Next(ctx)
				if err != nil {
					if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
						if errors.Is(err, io.EOF) {
							err = errors.New("the workspace file folder was removed or moved")
						}
						reportFailure(err)
					}
					return
				}
				touched := false
				for _, ev := range evs {
					if bases[ev.Path] || bases[ev.OldPath] {
						touched = true
						break
					}
				}
				if touched {
					a.post.Post(func() {
						if current() {
							a.reloadCodeWorkspace(workspaceFile)
						}
					})
				}
			}
		})
	}
}

func (a *App) pollWorkspaceFile(workspaceFile string, gen int) {
	if a.gen != gen || !a.isCodeWorkspace() || a.workspaceID != workspaceFile {
		return
	}
	known := a.workspaceFileStamp
	a.safeGo("app/watch/pollWorkspaceFile", func() {
		stamp, ok := statFileStamp(workspaceFile)
		if !ok || stamp == known {
			return
		}
		a.post.Post(func() {
			if a.gen != gen || !a.isCodeWorkspace() || a.workspaceID != workspaceFile {
				return
			}
			a.workspaceFileStamp = stamp
			a.reloadCodeWorkspace(workspaceFile)
		})
	})
}

func (a *App) pollWorkspaceFolder(root string, gen int) {
	if a.gen != gen || !a.isWorkspaceFolder(root) {
		return
	}
	type docCheck struct {
		path    string
		stamp   fileStamp
		removed bool
	}
	type dirCheck struct {
		dir   string
		stamp fileStamp
	}
	var docs []docCheck
	for _, d := range a.docs {
		if d == nil || d.untitled || d.loading || !withinDocumentPath(root, d.path) {
			continue
		}
		docs = append(docs, docCheck{path: d.path, stamp: d.stamp, removed: d.gone})
	}
	var dirs []dirCheck
	for dir, st := range a.dirs {
		if st == nil || !st.loaded || st.loading || !withinDiskPath(root, dir) {
			continue
		}
		dirs = append(dirs, dirCheck{dir: dir, stamp: st.stamp})
	}
	var wsFile string
	var wsStamp fileStamp
	if a.isCodeWorkspace() && withinDiskPath(root, a.workspaceID) {
		if st, _, ok := a.watchers.statusOf(watchKindWorkspaceFile, a.workspaceID); !ok || st != watchActive {
			wsFile = a.workspaceID
			wsStamp = a.workspaceFileStamp
		}
	}
	if len(docs) == 0 && len(dirs) == 0 && wsFile == "" {
		return
	}
	a.safeGo("app/watch/pollWorkspaceFolder", func() {
		var reloadDocs []string
		var removedDocs []string
		for _, dc := range docs {
			fi, err := os.Stat(dc.path)
			if err != nil {
				if os.IsNotExist(err) && !dc.removed {
					removedDocs = append(removedDocs, dc.path)
				}
				continue
			}
			stamp := fileStamp{fi.Size(), fi.ModTime()}
			if dc.removed || stamp != dc.stamp {
				reloadDocs = append(reloadDocs, dc.path)
			}
		}
		type dirUpdate struct {
			dir     string
			stamp   fileStamp
			removed bool
			refresh bool
		}
		var dirUpdates []dirUpdate
		for _, dc := range dirs {
			fi, err := os.Stat(dc.dir)
			if err != nil {
				if os.IsNotExist(err) {
					dirUpdates = append(dirUpdates, dirUpdate{dir: dc.dir, removed: true})
				}
				continue
			}
			stamp := fileStamp{fi.Size(), fi.ModTime()}
			if dc.stamp == (fileStamp{}) {
				dirUpdates = append(dirUpdates, dirUpdate{dir: dc.dir, stamp: stamp})
			} else if stamp != dc.stamp {
				dirUpdates = append(dirUpdates, dirUpdate{dir: dc.dir, stamp: stamp, refresh: true})
			}
		}
		var newWSStamp fileStamp
		reloadWS := false
		if wsFile != "" {
			if stamp, ok := statFileStamp(wsFile); ok && stamp != wsStamp {
				newWSStamp = stamp
				reloadWS = true
			}
		}
		if len(reloadDocs) == 0 && len(removedDocs) == 0 && len(dirUpdates) == 0 && !reloadWS {
			return
		}
		a.post.Post(func() {
			if a.gen != gen || !a.isWorkspaceFolder(root) {
				return
			}
			for _, p := range removedDocs {
				a.markDocsRemoved(p)
			}
			for _, p := range reloadDocs {
				if d := a.docs[p]; d != nil && !d.untitled {
					a.reloadDoc(d)
				}
			}
			for _, du := range dirUpdates {
				if du.removed {
					a.removedWorkspaceEntries(du.dir)
					a.refreshDir(filepath.Dir(du.dir))
					continue
				}
				if st := a.dirs[du.dir]; st != nil {
					st.stamp = du.stamp
					if du.refresh {
						a.refreshDir(du.dir)
					}
				}
			}
			if reloadWS && a.isCodeWorkspace() && a.workspaceID == wsFile {
				a.workspaceFileStamp = newWSStamp
				a.reloadCodeWorkspace(wsFile)
			}
		})
	})
}

func workspaceFileWatchTargets(workspaceFile string) map[string]map[string]bool {
	targets := map[string]map[string]bool{}
	seen := map[string]bool{}
	add := func(file string) {
		// A path through a symlinked ancestor (macOS /var -> /private/var)
		// resolves to the same file: watching both would run two watchers
		// of one directory.
		key := canonicalDiskPath(file)
		if seen[key] {
			return
		}
		seen[key] = true
		dir, base := filepath.Dir(file), filepath.Base(file)
		if targets[dir] == nil {
			targets[dir] = map[string]bool{}
		}
		targets[dir][base] = true
	}
	add(workspaceFile)
	target := ""
	if resolved, err := filepath.EvalSymlinks(workspaceFile); err == nil {
		target = resolved
	} else if link, err := os.Readlink(workspaceFile); err == nil {
		if !filepath.IsAbs(link) {
			link = filepath.Join(filepath.Dir(workspaceFile), link)
		}
		target = filepath.Clean(link)
	}
	if target != "" && target != workspaceFile {
		add(target)
	}
	return targets
}

func (a *App) reloadCodeWorkspace(workspaceFile string) {
	if !a.isCodeWorkspace() || a.workspaceID != workspaceFile {
		return
	}
	parsed, err := workspace.ReadCodeWorkspace(workspaceFile)
	if err != nil {
		// Editors replace workspace files through a temporary name; a remove
		// or half-written rename is followed by the complete file. Keeping the
		// last valid membership is safer than dropping the workspace under the user.
		a.logWarnf("workspace reload: %v", err)
		return
	}
	if stamp, ok := statFileStamp(workspaceFile); ok {
		a.workspaceFileStamp = stamp
	}
	a.applyWorkspaceSettings(parsed.Settings)
	a.syncWorkspaceFolders(parsed.Folders)
}

func (a *App) startWatchFolder(root string) {
	watch := watchFiles
	if watch == nil || root == "" {
		return
	}
	if a.watchCancels == nil {
		a.watchCancels = map[string]context.CancelFunc{}
	}
	if cancel := a.watchCancels[root]; cancel != nil {
		cancel()
	}
	a.watchers.stopRetry(watchKindWorkspace, root)
	ctx, cancel := context.WithCancel(a.gitCtx())
	a.watchCancels[root] = cancel
	gen := a.gen
	wsCtx := a.gitCtx()
	rootSettings := a.settingsForRoot(root)
	watchExclude := workspaceExcludeRules{patterns: rootSettings.FilesWatcherExclude, clauses: rootSettings.FilesWatcherExcludeWhen}
	current := func() bool {
		return a.gen == gen && ctx.Err() == nil && a.isWorkspaceFolder(root)
	}
	reportFailure := func(err error) {
		a.post.Post(func() {
			if !current() {
				return
			}
			a.watchers.setStatus(watchKindWorkspace, root, watchFailed, err)
			if !a.watchers.scheduleRetry(wsCtx, a.post.Post, watchKindWorkspace, root, func() {
				if a.gen == gen && a.isWorkspaceFolder(root) {
					a.startWatchFolder(root)
				}
			}) {
				a.watchers.startPolling(wsCtx, a.post.Post, watchKindWorkspace, root, func() {
					if a.gen == gen && a.isWorkspaceFolder(root) {
						a.pollWorkspaceFolder(root, gen)
					}
				})
			}
		})
	}
	a.safeGo("app/watch/startWatchFolder", func() {
		// What git ignores is left out first, as build output, so that a
		// large project stays within what a watch can follow file by file.
		// Single files git ignores are still watched, as an .env open in
		// a tab.
		ignored := readIgnored(ctx, root)
		a.post.Post(func() {
			if current() {
				if a.ignored == nil {
					a.ignored = map[string]*git.Ignored{}
				}
				a.ignored[root] = ignored
				a.syncExpandedDirWatches()
			}
		})
		ignore := func(rel string, isDir bool) bool {
			return excludedByRules(watchExclude, root, filepath.ToSlash(rel)) || isDir && (workspace.IgnoredRel(rel) || ignored.Dir(rel))
		}
		if ctx.Err() != nil {
			return
		}
		hintsOnly := false
		w, err := watch(ctx, root, mygo.FileWatchOptions{Recursive: true, Ignore: ignore})
		if errors.Is(err, mygo.ErrWatchLimit) {
			a.logf("watch: too many entries, falling back to hints")
			hintsOnly = true
			w, err = watch(ctx, root, mygo.FileWatchOptions{Recursive: true, Ignore: ignore, HintsOnly: true})
		}
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
				reportFailure(err)
			}
			return
		}
		status := watchActive
		if hintsOnly {
			status = watchHintsOnly
		}
		a.post.Post(func() {
			if current() {
				a.watchers.setStatus(watchKindWorkspace, root, status, nil)
			}
		})
		defer w.Close()
		for {
			evs, err := w.Next(ctx)
			if err != nil {
				if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
					if errors.Is(err, io.EOF) {
						err = errors.New("the folder was removed or moved")
					}
					reportFailure(err)
				}
				return
			}
			a.post.Post(func() {
				if current() {
					a.applyEventsAt(root, evs)
				}
			})
		}
	})
}

// applyEvents refreshes what changes on disk touch: the loaded
// directories they are in, and the open documents they name.
func (a *App) applyEvents(evs []mygo.FileEvent) {
	root := a.root
	if root == "" {
		return
	}
	a.applyEventsAt(root, evs)
}

func (a *App) applyEventsAt(root string, evs []mygo.FileEvent) {
	if !a.withinWorkspace(root) {
		return
	}
	if len(evs) > 0 {
		a.scheduleGitRefreshForWorkspaceEvents(root, evs)
		a.syncDocumentEvents(root, evs, docSyncOptions{})
	}
	dirs := map[string]bool{}
	folderSettingsTouched := false
	taskMarkersTouched := false
	for _, ev := range evs {
		if path.Base(ev.Path) == ".gitignore" || path.Base(ev.Path) == "exclude" && strings.Contains(ev.Path, ".git/info") {
			a.rereadIgnoredAt(root, a.gitCtx(), a.gen)
		}
		// What a watch reports is relative to the root; joining it
		// confined keeps a malformed report from naming anything outside
		// the workspace, however it got into the stream.
		p, err := workspace.JoinRel(root, ev.Path)
		if err != nil {
			continue
		}
		if p == filepath.Join(root, ".vscode", "settings.json") {
			folderSettingsTouched = true
		}
		switch filepath.Base(p) {
		case "go.mod", "package.json", "Cargo.toml", "Makefile", "GNUmakefile", "pyproject.toml", "run.json":
			taskMarkersTouched = true
		}
		switch ev.Op {
		case mygo.FileHint:
			// Something under p changed: read again what is loaded there.
			for dir := range a.dirs {
				if workspace.Within(p, dir) {
					dirs[dir] = true
				}
			}
			continue
		case mygo.FileRename:
			old, err := workspace.JoinRel(root, ev.OldPath)
			if err != nil {
				continue
			}
			dirs[filepath.Dir(old)] = true
			a.removedWorkspaceEntries(old)
		case mygo.FileRemove:
			a.removedWorkspaceEntries(p)
		}
		if a.problems.started && !ev.IsDir && (ev.Op == mygo.FileCreate || ev.Op == mygo.FileRename) {
			a.startProblemServer(p)
		}
		if ev.Path != "." {
			dirs[filepath.Dir(p)] = true
		}
		if ev.IsDir {
			dirs[p] = true
		}
	}
	if folderSettingsTouched {
		// The project's own nesting and exclude rules changed: apply them again, to
		// every directory listed and not only to the one that holds them.
		a.reloadFolderSettings()
		for _, folder := range a.workspaceFolders {
			a.startWatchFolder(folder.Path)
		}
		for dir := range a.dirs {
			dirs[dir] = true
		}
	}
	for dir := range dirs {
		a.refreshDir(dir)
	}
	if folderSettingsTouched {
		a.regroup()
		a.invalidateQuickFiles()
		a.filter.forQuery, a.filter.tree, a.filter.roots = "", nil, nil
		if a.find.opts.Query != "" {
			a.runFind()
		}
	}
	if taskMarkersTouched {
		a.refreshDiscoveredTasks()
	}
	if len(evs) > 0 {
		a.quick.files, a.quick.err = nil, nil // Open Quickly lists them again when next opened
		a.quick.scanGen++
		if q := &a.quick; q.open.Peek() && !strings.HasPrefix(q.query, ">") &&
			!strings.HasPrefix(q.query, "#") && !strings.HasPrefix(q.query, "@") {
			// An open panel consuming the file list re-ranks — and with the
			// list gone, re-scans — on its next frame: the invalidation is
			// the retry point for a sticky scan error, and the answer to a
			// file list that no longer matches the disk. Command and symbol
			// queries do not consume the list and keep their results.
			q.ranked = "\x00"
			q.refreshView()
		}
		a.filter.forQuery = ""
		a.filter.refreshView()
	}
}

// removed marks the documents at or under p as gone; their tabs stay
// until the user closes them.
func (a *App) removed(p string) {
	a.markDocsRemoved(p)
	a.removedWorkspaceEntries(p)
}

func (a *App) removedWorkspaceEntries(p string) {
	// The folder itself and those under it: their rows go once their
	// parent is read again.
	for dir := range a.dirs {
		if workspace.Within(p, dir) {
			delete(a.dirs, dir)
		}
	}
	if a.treeOpen != nil {
		for _, open := range a.treeOpen.PeekKeys() {
			if workspace.Within(p, open) {
				a.treeOpen.Delete(open)
			}
		}
	}
	for dir, w := range a.dirWatches {
		if workspace.Within(p, dir) {
			w.cancel()
			delete(a.dirWatches, dir)
		}
	}
	a.bookmarks.Forget(p)
}

// handleMissingDir cleans up a non-root workspace directory that no longer
// exists on disk and refreshes its parent so stale rows disappear instead of
// sticking on an error placeholder.
func (a *App) handleMissingDir(dir string) bool {
	if dir == "" || a.isWorkspaceFolder(dir) || !a.withinWorkspace(dir) {
		return false
	}
	a.removed(dir)
	if parent := filepath.Dir(dir); parent != dir && a.withinWorkspace(parent) {
		a.refreshDir(parent)
	}
	return true
}

func (a *App) stopAllExpandedDirWatches() {
	for dir, w := range a.dirWatches {
		w.cancel()
		delete(a.dirWatches, dir)
	}
	a.dirWatches = nil
}

// dirWatchIgnored reports whether dir is skipped by the workspace root's
// recursive watch (because it or an ancestor is git-ignored, built-in
// ignored, or matched by files.watcherExclude).
func (a *App) dirWatchIgnored(root, dir string) bool {
	if root == "" || dir == "" || dir == root || !workspace.Within(root, dir) {
		return false
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." {
		return false
	}
	slashRel := filepath.ToSlash(rel)
	if workspace.IgnoredRel(slashRel) {
		return true
	}
	if ig := a.ignored[root]; ig != nil && ig.Dir(slashRel) {
		return true
	}
	watchExclude := workspaceExcludeRules{
		patterns: a.workspaceSettings.FilesWatcherExclude,
		clauses:  a.workspaceSettings.FilesWatcherExcludeWhen,
	}
	for p := slashRel; p != "" && p != "."; {
		if excludedByRules(watchExclude, root, p) {
			return true
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			break
		}
		p = p[:i]
	}
	return false
}

// dirVisibleOpen reports whether dir and every collapsible ancestor up to root
// are currently expanded in the project tree.
func (a *App) dirVisibleOpen(root, dir string) bool {
	if a.treeOpen == nil || root == "" || dir == "" || !workspace.Within(root, dir) {
		return false
	}
	checkRoot := len(a.workspaceFolders) > 1 || a.isCodeWorkspace()
	for p := dir; ; p = filepath.Dir(p) {
		if p == root {
			return !checkRoot || a.treeOpen.PeekHas(root)
		}
		if !a.treeOpen.PeekHas(p) {
			return false
		}
		parent := filepath.Dir(p)
		if parent == p {
			return false
		}
	}
}

// syncExpandedDirWatches keeps a non-recursive watch on each visible expanded
// directory skipped by the workspace's recursive watch, and stops watches once
// the folder collapses or leaves the workspace.
func (a *App) syncExpandedDirWatches() {
	if watchFiles == nil || a.wsCtx == nil || a.treeOpen == nil {
		a.stopAllExpandedDirWatches()
		return
	}
	if a.filtering() {
		return
	}
	var candidates []string
	for _, dir := range a.treeOpen.PeekKeys() {
		root := a.workspaceRootForPath(dir)
		if root == "" || dir == root || !a.dirVisibleOpen(root, dir) {
			continue
		}
		if e, ok := a.entry(dir); !ok || !e.Dir {
			continue
		}
		if !a.dirWatchIgnored(root, dir) {
			continue
		}
		candidates = append(candidates, dir)
	}
	slices.Sort(candidates)
	if len(candidates) > maxExpandedDirWatches {
		candidates = candidates[:maxExpandedDirWatches]
	}
	want := make(map[string]bool, len(candidates))
	for _, dir := range candidates {
		want[dir] = true
	}
	for dir, w := range a.dirWatches {
		if !want[dir] {
			w.cancel()
			delete(a.dirWatches, dir)
		}
	}
	for _, dir := range candidates {
		if a.dirWatches[dir] != nil {
			continue
		}
		if root := a.workspaceRootForPath(dir); root != "" {
			a.startExpandedDirWatch(root, dir)
		}
	}
}

func (a *App) startExpandedDirWatch(root, dir string) {
	watch := watchFiles
	if watch == nil || a.wsCtx == nil || root == "" || dir == "" {
		return
	}
	if a.dirWatches == nil {
		a.dirWatches = map[string]*expandedDirWatch{}
	}
	if old := a.dirWatches[dir]; old != nil {
		old.cancel()
	}
	ctx, cancel := context.WithCancel(a.wsCtx)
	handle := &expandedDirWatch{cancel: cancel}
	a.dirWatches[dir] = handle
	gen := a.gen
	current := func() bool {
		return a.gen == gen && ctx.Err() == nil && a.dirWatches[dir] == handle && a.isWorkspaceFolder(root)
	}
	a.safeGo("app/watch/expandedDir", func() {
		w, err := watch(ctx, dir, mygo.FileWatchOptions{Recursive: false})
		if err != nil {
			missing := errors.Is(err, fs.ErrNotExist)
			a.post.Post(func() {
				if a.gen == gen && a.dirWatches[dir] == handle {
					delete(a.dirWatches, dir)
					if missing && ctx.Err() == nil {
						a.handleMissingDir(dir)
					}
				}
			})
			return
		}
		defer w.Close()
		// Refresh once after the watch is active so changes made while the
		// folder was collapsed (or before the watch started) are reflected.
		a.post.Post(func() {
			if current() {
				if d := a.dirs[dir]; d != nil {
					d.loading = false
					a.loadDir(dir)
				}
			}
		})
		for {
			evs, err := w.Next(ctx)
			if err != nil {
				gone := ctx.Err() == nil && errors.Is(err, io.EOF)
				a.post.Post(func() {
					if a.gen == gen && a.dirWatches[dir] == handle {
						delete(a.dirWatches, dir)
						if gone {
							a.handleMissingDir(dir)
						}
					}
				})
				return
			}
			a.post.Post(func() {
				if current() {
					a.applyExpandedDirEvents(root, dir, evs)
				}
			})
		}
	})
}

func joinWatchRel(base, rel string) string {
	if rel == "" || rel == "." {
		return base
	}
	if base == "" || base == "." {
		return rel
	}
	return path.Join(base, rel)
}

func (a *App) applyExpandedDirEvents(root, dir string, evs []mygo.FileEvent) {
	if !a.withinWorkspace(root) || !a.withinWorkspace(dir) || len(evs) == 0 {
		return
	}
	a.invalidateHover()
	if !a.gitIgnores(dir) {
		if relBase, err := filepath.Rel(root, dir); err == nil {
			relBase = filepath.ToSlash(relBase)
			translated := make([]mygo.FileEvent, 0, len(evs))
			for _, ev := range evs {
				ev.Path = joinWatchRel(relBase, ev.Path)
				if ev.OldPath != "" {
					ev.OldPath = joinWatchRel(relBase, ev.OldPath)
				}
				translated = append(translated, ev)
			}
			a.scheduleGitRefreshForWorkspaceEvents(root, translated)
		}
	}
	dirs := map[string]bool{}
	for _, ev := range evs {
		p, err := workspace.JoinRel(dir, ev.Path)
		if err != nil {
			continue
		}
		switch ev.Op {
		case mygo.FileHint:
			for loaded := range a.dirs {
				if workspace.Within(p, loaded) {
					dirs[loaded] = true
				}
			}
			for _, d := range a.docs {
				if workspace.Within(p, d.path) {
					a.reloadDoc(d)
				}
			}
			continue
		case mygo.FileRename:
			old, err := workspace.JoinRel(dir, ev.OldPath)
			if err != nil {
				continue
			}
			dirs[filepath.Dir(old)] = true
			a.removed(old)
		case mygo.FileRemove:
			a.removed(p)
			if ev.Path == "." {
				if parent := filepath.Dir(dir); parent != dir && a.withinWorkspace(parent) {
					dirs[parent] = true
				}
				continue
			}
		case mygo.FileCreate, mygo.FileWrite:
			delete(a.problems.disk, p)
			if d := a.docs[p]; d != nil {
				a.reloadDoc(d)
			}
		}
		if ev.Path != "." {
			dirs[filepath.Dir(p)] = true
		}
		if ev.IsDir {
			dirs[p] = true
		}
	}
	for target := range dirs {
		a.refreshDir(target)
	}
	a.filter.forQuery = ""
	a.filter.refreshView()
}

// readIgnored is what git ignores in root, nothing outside a repository;
// tests leave git out of their watches.
var readIgnored = func(ctx context.Context, root string) *git.Ignored {
	ig, _ := git.ReadIgnored(ctx, root)
	return ig
}

func (a *App) rereadIgnoredAt(root string, ctx context.Context, gen int) {
	rootsEpoch := a.workspaceRootsEpoch
	a.safeGo("app/watch/rereadIgnoredAt", func() {
		ig := readIgnored(ctx, root)
		a.post.Post(func() {
			if a.gen == gen && a.workspaceRootsEpoch == rootsEpoch && a.isWorkspaceFolder(root) {
				if a.ignored == nil {
					a.ignored = map[string]*git.Ignored{}
				}
				a.ignored[root] = ig
				a.syncExpandedDirWatches()
			}
		})
	})
}

// gitIgnores reports whether git ignores p, a path of the workspace,
// which the tree dims, as VS Code does.
func (a *App) gitIgnores(p string) bool {
	root := a.workspaceRootForPath(p)
	if root == "" {
		root = a.root
	}
	ignored := a.ignored[root]
	if ignored == nil || !workspace.Within(root, p) || p == root {
		return false
	}
	rel, err := filepath.Rel(root, p)
	return err == nil && ignored.Has(filepath.ToSlash(rel))
}
