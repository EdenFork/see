package app

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"github.com/egoist/mygo"
)

type recordedWatch struct {
	ctx    context.Context
	events chan []mygo.FileEvent
	opts   mygo.FileWatchOptions
}

func (w *recordedWatch) Next(ctx context.Context) ([]mygo.FileEvent, error) {
	select {
	case evs := <-w.events:
		return evs, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (w *recordedWatch) Close() error { return nil }

type recordedWatches struct {
	mu      sync.Mutex
	byRoot  map[string]*recordedWatch
	started map[string]int
}

func (r *recordedWatches) start(ctx context.Context, root string, opts mygo.FileWatchOptions) (fileWatcher, error) {
	w := &recordedWatch{
		ctx:    ctx,
		events: make(chan []mygo.FileEvent, 8),
		opts:   opts,
	}
	key := canonicalDiskPath(root)
	r.mu.Lock()
	r.byRoot[key] = w
	r.started[key]++
	r.mu.Unlock()
	return w, nil
}

func (r *recordedWatches) at(root string) *recordedWatch {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.byRoot[canonicalDiskPath(root)]
}

func (r *recordedWatches) count(root string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.started[canonicalDiskPath(root)]
}

func installRecordedWatches(t *testing.T) *recordedWatches {
	t.Helper()
	watches := &recordedWatches{
		byRoot:  map[string]*recordedWatch{},
		started: map[string]int{},
	}
	old := watchFiles
	watchFiles = watches.start
	t.Cleanup(func() { watchFiles = old })
	return watches
}

func writeNestedFile(t *testing.T, dir, name, text string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, name, text)
}

func TestExpandedIgnoredDirWatchesAndRefreshesOnDelete(t *testing.T) {
	root := gitRepo(t, map[string]string{
		".gitignore": "reports/\n",
		"src/a.go":   "package src\n",
	})
	reports := filepath.Join(root, "reports")
	victim := filepath.Join(reports, "atlas-migration-27648281")
	survivor := filepath.Join(reports, "bundle-baselines-b29ba162")
	src := filepath.Join(root, "src")
	writeNestedFile(t, victim, "log.txt", "gone soon\n")
	writeNestedFile(t, survivor, "log.txt", "stays\n")

	watches := installRecordedWatches(t)
	h := newHarness(t, root)
	t.Cleanup(h.a.wsCancel)
	h.settleFrames(func() bool {
		return h.a.ignored != nil && h.a.ignored[h.a.root] != nil && h.treeHas(reports) && h.treeHas(src)
	})

	// Ignored folders are not watched until expanded.
	if watches.at(reports) != nil {
		t.Fatal("collapsed ignored directory started a watch prematurely")
	}

	// Expanding a non-ignored folder does not add an extra watch: the
	// workspace's recursive watch already covers it.
	h.a.treeOpen.Add(src)
	h.settleFrames(func() bool { return h.treeHas(filepath.Join(src, "a.go")) })
	if watches.at(src) != nil {
		t.Fatal("non-ignored directory started a duplicate expanded watch")
	}

	// Expanding a git-ignored folder starts a non-recursive watch on it.
	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool {
		return watches.at(reports) != nil && h.treeHas(victim) && h.treeHas(survivor)
	})
	rw := watches.at(reports)
	if rw.opts.Recursive {
		t.Fatal("expanded ignored directory watch should be non-recursive")
	}

	// Deleting a child folder externally refreshes reports and removes the row.
	if err := os.RemoveAll(victim); err != nil {
		t.Fatal(err)
	}
	rw.events <- []mygo.FileEvent{{Op: mygo.FileRemove, Path: filepath.Base(victim), IsDir: true}}
	h.settleFrames(func() bool { return !h.treeHas(victim) })
	if !h.treeHas(survivor) {
		t.Fatal("surviving sibling disappeared after deleting another child")
	}
	if h.treeHas(victim + errorSuffix) {
		t.Fatal("deleted folder left an error placeholder row")
	}

	// Collapsing stops the watch.
	h.a.treeOpen.Delete(reports)
	h.settleFrames(func() bool { return len(h.a.dirWatches) == 0 })
	select {
	case <-rw.ctx.Done():
	default:
		t.Fatal("collapsing ignored directory did not cancel its watch")
	}

	// Changes made while collapsed are picked up when expanded again.
	if err := os.RemoveAll(survivor); err != nil {
		t.Fatal(err)
	}
	beforeCount := watches.count(reports)
	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool {
		return watches.count(reports) > beforeCount && !h.treeHas(survivor)
	})
}

func TestExpandedIgnoredDirDeletedItselfRefreshesParent(t *testing.T) {
	root := gitRepo(t, map[string]string{
		".gitignore": "reports/\n",
		"keep.txt":   "keep\n",
	})
	reports := filepath.Join(root, "reports")
	writeNestedFile(t, reports, "a.txt", "a\n")

	watches := installRecordedWatches(t)
	h := newHarness(t, root)
	t.Cleanup(h.a.wsCancel)
	h.settleFrames(func() bool {
		return h.a.ignored != nil && h.a.ignored[h.a.root] != nil && h.treeHas(reports)
	})

	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool {
		return watches.at(reports) != nil && h.treeHas(filepath.Join(reports, "a.txt"))
	})
	rw := watches.at(reports)

	if err := os.RemoveAll(reports); err != nil {
		t.Fatal(err)
	}
	rw.events <- []mygo.FileEvent{{Op: mygo.FileRemove, Path: ".", IsDir: true}}
	h.settleFrames(func() bool { return !h.treeHas(reports) })
	if h.a.treeOpen.Has(reports) {
		t.Fatal("deleted ignored folder remained in treeOpen")
	}
	if len(h.a.dirWatches) != 0 {
		t.Fatalf("dirWatches not cleaned up after watched dir removal: %d", len(h.a.dirWatches))
	}
}

func TestExpandedIgnoredNestedDirStopsWhenAncestorCollapses(t *testing.T) {
	root := gitRepo(t, map[string]string{
		".gitignore": "reports/\n",
		"keep.txt":   "keep\n",
	})
	reports := filepath.Join(root, "reports")
	nested := filepath.Join(reports, "sub")
	writeNestedFile(t, nested, "leaf.txt", "leaf\n")

	watches := installRecordedWatches(t)
	h := newHarness(t, root)
	t.Cleanup(h.a.wsCancel)
	h.settleFrames(func() bool {
		return h.a.ignored != nil && h.a.ignored[h.a.root] != nil && h.treeHas(reports)
	})

	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool { return watches.at(reports) != nil && h.treeHas(nested) })
	h.a.treeOpen.Add(nested)
	h.settleFrames(func() bool {
		return watches.at(nested) != nil && h.treeHas(filepath.Join(nested, "leaf.txt"))
	})
	nestedWatch := watches.at(nested)

	// Collapsing the ancestor hides nested, so nested's watch must stop too.
	h.a.treeOpen.Delete(reports)
	h.settleFrames(func() bool { return len(h.a.dirWatches) == 0 })
	select {
	case <-nestedWatch.ctx.Done():
	default:
		t.Fatal("collapsing ancestor did not cancel nested ignored directory watch")
	}

	// Re-expanding reports restores watches for both reports and nested.
	beforeNested := watches.count(nested)
	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool {
		return watches.count(nested) > beforeNested && len(h.a.dirWatches) == 2
	})
}

func TestLoadMissingSubdirRefreshesParentInsteadOfErrorRow(t *testing.T) {
	root := t.TempDir()
	reports := filepath.Join(root, "reports")
	victim := filepath.Join(reports, "atlas-migration-27648281")
	keep := filepath.Join(reports, "bundle-baselines-b29ba162")
	writeNestedFile(t, victim, "a.txt", "a\n")
	writeNestedFile(t, keep, "b.txt", "b\n")

	h := newHarness(t, root)
	h.settleFrames(func() bool { return h.treeHas(reports) })
	h.a.treeOpen.Add(reports)
	h.settleFrames(func() bool { return h.treeHas(victim) && h.treeHas(keep) })

	// Delete the subfolder on disk without emitting any watcher event (as when
	// watching is disabled or a collapsed ignored directory went stale).
	if err := os.RemoveAll(victim); err != nil {
		t.Fatal(err)
	}

	// Expanding the deleted subfolder should refresh reports and drop the row
	// rather than getting stuck on "Could not read this folder: it does not exist".
	h.a.treeOpen.Add(victim)
	h.settleFrames(func() bool { return !h.treeHas(victim) })
	if h.treeHas(victim + errorSuffix) {
		t.Fatal("missing subfolder showed an error placeholder instead of refreshing its parent")
	}
	if h.a.treeOpen.Has(victim) {
		t.Fatal("missing subfolder remained in treeOpen")
	}
	if !h.treeHas(keep) {
		t.Fatal("surviving sibling disappeared after parent refresh")
	}
}

func TestLoadBrokenSymlinkStillShowsErrorRow(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require elevated privileges on Windows")
	}
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link-dir")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, root)
	h.settleFrames(func() bool { return h.treeHas(link) })

	// Break the symlink target while leaving the symlink itself in root.
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	h.a.treeOpen.Add(link)
	h.settleFrames(func() bool { return h.treeHas(link + errorSuffix) })
}

func TestExpandedBuiltinIgnoredDirGetsNonRecursiveWatch(t *testing.T) {
	root := t.TempDir()
	buildDir := filepath.Join(root, "build")
	outFile := filepath.Join(buildDir, "artifact.bin")
	writeNestedFile(t, buildDir, "artifact.bin", "data\n")

	watches := installRecordedWatches(t)
	h := newHarness(t, root)
	t.Cleanup(h.a.wsCancel)
	h.settleFrames(func() bool { return h.treeHas(buildDir) })

	h.a.treeOpen.Add(buildDir)
	h.settleFrames(func() bool { return watches.at(buildDir) != nil && h.treeHas(outFile) })
	bw := watches.at(buildDir)
	if bw.opts.Recursive {
		t.Fatal("expanded build directory watch should be non-recursive")
	}

	if err := os.Remove(outFile); err != nil {
		t.Fatal(err)
	}
	bw.events <- []mygo.FileEvent{{Op: mygo.FileRemove, Path: "artifact.bin"}}
	h.settleFrames(func() bool { return !h.treeHas(outFile) })
}
