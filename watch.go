package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/fsnotify/fsnotify"
)

const defaultWatchDebounce = 300 * time.Millisecond

var alwaysIgnored = []string{".git", "node_modules"}

// WatchConfig selects the files whose changes run a command again.
type WatchConfig struct {
	Paths    []string `yaml:"paths" validate:"required,min=1,dive,required"`
	Include  []string `yaml:"include"`
	Ignore   []string `yaml:"ignore"`
	Debounce string   `yaml:"debounce"`
}

func validateWatchPatterns(c CommandConfig) error {
	for _, patterns := range [][]string{c.Watch.Include, c.Watch.Ignore} {
		for _, pattern := range patterns {
			if _, err := path.Match(pattern, ""); err != nil || pattern == "" {
				return fmt.Errorf("invalid watch pattern %q in command %q", pattern, c.Name)
			}
			if strings.Contains(pattern, "**") {
				return fmt.Errorf("watch pattern %q in command %q: ** is not supported, a pattern without a slash matches at any depth", pattern, c.Name)
			}
		}
	}
	return nil
}

// fileWatcher reports debounced changes to the files selected by a WatchConfig.
type fileWatcher struct {
	fs       *fsnotify.Watcher
	dirs     []string
	files    []string
	include  []string
	ignore   []string
	debounce time.Duration
	changes  chan struct{}
	done     chan struct{}
	name     string
}

func newFileWatcher(name string, cfg WatchConfig) (*fileWatcher, error) {
	fsWatcher, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	w := &fileWatcher{
		fs:       fsWatcher,
		include:  cfg.Include,
		ignore:   append(append([]string{}, alwaysIgnored...), cfg.Ignore...),
		debounce: defaultWatchDebounce,
		changes:  make(chan struct{}, 1),
		done:     make(chan struct{}),
		name:     name,
	}
	if cfg.Debounce != "" {
		w.debounce, _ = time.ParseDuration(cfg.Debounce) //nolint:errcheck // Validated before execution.
	}
	for _, p := range cfg.Paths {
		if err := w.addPath(p); err != nil {
			return nil, errors.Join(fmt.Errorf("watch %q: %w", p, err), fsWatcher.Close())
		}
	}
	go w.run()
	return w, nil
}

func (w *fileWatcher) addPath(p string) error {
	abs, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return err
	}
	if info.IsDir() {
		root, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return err
		}
		w.dirs = append(w.dirs, root)
		_, err = w.addTree(root)
		return err
	}
	// Watch the parent, because many editors save by replacing the file.
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return err
	}
	w.files = append(w.files, filepath.Join(parent, filepath.Base(abs)))
	return w.fs.Add(parent)
}

// addTree watches root and its visible subdirectories. It reports whether they
// already contain a selected file.
func (w *fileWatcher) addTree(root string) (bool, error) {
	found := false
	err := filepath.WalkDir(root, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			if name == root && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil // Entries can disappear or be unreadable while walking.
		}
		if !entry.IsDir() {
			found = found || w.matches(name)
			return nil
		}
		if !w.visible(name) {
			return filepath.SkipDir
		}
		if err := w.fs.Add(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	})
	return found, err
}

func (w *fileWatcher) run() {
	defer close(w.done)
	timer := time.NewTimer(w.debounce)
	timer.Stop()
	defer timer.Stop()
	for {
		select {
		case event, ok := <-w.fs.Events:
			if !ok {
				return
			}
			if w.relevant(event) {
				timer.Reset(w.debounce)
			}
		case err, ok := <-w.fs.Errors:
			if !ok {
				return
			}
			baseLog("[%s] watch error: %v", w.name, err)
			if errors.Is(err, fsnotify.ErrEventOverflow) {
				timer.Reset(w.debounce) // Events were lost, so assume a change.
			}
		case <-timer.C:
			select {
			case w.changes <- struct{}{}:
			default: // A change is already waiting to be handled.
			}
		}
	}
}

func (w *fileWatcher) relevant(event fsnotify.Event) bool {
	if event.Op == fsnotify.Chmod {
		return false
	}
	info, err := os.Lstat(event.Name)
	if err != nil || !info.IsDir() {
		return w.matches(event.Name)
	}
	if !event.Has(fsnotify.Create) || !w.visible(event.Name) {
		return false
	}
	found, err := w.addTree(event.Name)
	if err != nil {
		baseLog("[%s] watch error: %v", w.name, err)
	}
	return found
}

func (w *fileWatcher) close() {
	_ = w.fs.Close() //nolint:errcheck // Nothing depends on the watcher anymore.
	<-w.done
}

// matches reports whether a change to the named file must run the command again.
func (w *fileWatcher) matches(name string) bool {
	for _, file := range w.files {
		if name == file {
			return true
		}
	}
	for _, dir := range w.dirs {
		rel, ok := relativeTo(dir, name)
		if ok && !w.ignored(rel) && (len(w.include) == 0 || matchesAny(w.include, rel)) {
			return true
		}
	}
	return false
}

// visible reports whether a directory belongs to a watched tree and is not ignored.
func (w *fileWatcher) visible(name string) bool {
	for _, dir := range w.dirs {
		if rel, ok := relativeTo(dir, name); ok && !w.ignored(rel) {
			return true
		}
	}
	return false
}

// ignored checks a slash-separated relative path and each of its parents.
func (w *fileWatcher) ignored(rel string) bool {
	for ; rel != "."; rel = path.Dir(rel) {
		if matchesAny(w.ignore, rel) {
			return true
		}
	}
	return false
}

func relativeTo(dir, name string) (string, bool) {
	rel, err := filepath.Rel(dir, name)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// matchesAny matches patterns without a slash against the last path element and
// the others against the whole relative path.
func matchesAny(patterns []string, rel string) bool {
	for _, pattern := range patterns {
		pattern = path.Clean(pattern)
		target := rel
		if !strings.Contains(pattern, "/") {
			target = path.Base(rel)
		}
		if ok, _ := path.Match(pattern, target); ok { //nolint:errcheck // Validated before execution.
			return true
		}
	}
	return false
}

// runWatched keeps running a command each time its files change, until stopped.
// It reports a failure only when the files cannot be watched.
func runWatched(c CommandConfig, signals stopSignals, run func(stopSignals)) bool {
	watcher, err := newFileWatcher(c.Name, *c.Watch)
	if err != nil {
		baseLog("[%s] cannot watch files: %v", c.Name, err)
		return true
	}
	defer watcher.close()
	for {
		if !runUntilChange(c.Name, watcher.changes, signals, run) {
			if waitDelay(0, signals.stop) {
				return false
			}
			baseLog("[%s] waiting for file changes", c.Name)
			select {
			case <-signals.stop:
				return false
			case <-watcher.changes:
				baseLog("[%s] files changed, running again", c.Name)
			}
		}
		if waitDelay(0, signals.stop) {
			return false
		}
	}
}

// runUntilChange runs the command once, stopping it when files change or when
// signals ask for it. It reports whether a change was handled.
func runUntilChange(name string, changes <-chan struct{}, signals stopSignals, run func(stopSignals)) bool {
	stop := make(chan struct{})
	finished := make(chan struct{})
	changed := make(chan bool)
	go func() {
		select {
		case <-finished:
			changed <- false
		case <-signals.stop:
			close(stop)
			changed <- false
		case <-changes:
			baseLog("[%s] files changed, restarting", name)
			close(stop)
			changed <- true
		}
	}()
	run(stopSignals{stop: stop, immediate: signals.immediate})
	close(finished)
	return <-changed
}
