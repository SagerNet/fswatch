package fswatch_test

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/sagernet/fswatch"

	"github.com/stretchr/testify/require"
)

func TestFileWatcher(t *testing.T) {
	t.Parallel()
	tempDir, err := os.MkdirTemp("", "sing-box-file-watcher-test")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)
	watchPath := filepath.Join(tempDir, "test")
	fileContent := "Hello world!"
	done := make(chan struct{})
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path: []string{watchPath},
		Callback: func(path string) {
			newContent, err := os.ReadFile(watchPath)
			require.NoError(t, err)
			require.Equal(t, fileContent, string(newContent))
			close(done)
		},
	})
	require.NoError(t, err)
	defer watcher.Close()
	require.NoError(t, watcher.Start())
	file, err := os.Create(watchPath)
	require.NoError(t, err)
	_, err = file.WriteString(fileContent)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("watch timeout")
	}
	done = make(chan struct{})
	require.NoError(t, os.Remove(watchPath))
	tempPath := filepath.Join(tempDir, "temp")
	require.NoError(t, os.WriteFile(tempPath, []byte(fileContent), 0o644))
	require.NoError(t, os.Rename(tempPath, watchPath))
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("watch timeout")
	}
	done = make(chan struct{})
	require.NoError(t, os.Remove(watchPath))
	require.NoError(t, os.WriteFile(tempPath, []byte(fileContent), 0o644))
	select {
	case <-done:
		t.Fatal("invalid event")
	case <-time.After(1 * time.Second):
	}
}

func TestWatchDirect(t *testing.T) {
	t.Parallel()
	tempDir, err := os.MkdirTemp("", "sing-box-file-watcher-test")
	require.NoError(t, err)
	defer os.RemoveAll(tempDir)
	watchPath := filepath.Join(tempDir, "test")
	file, err := os.Create(watchPath)
	require.NoError(t, err)
	_, err = file.WriteString("")
	require.NoError(t, err)
	require.NoError(t, file.Close())
	fileContent := "Hello world!"
	done := make(chan struct{})
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:   []string{watchPath},
		Direct: true,
		Callback: func(path string) {
			newContent, err := os.ReadFile(watchPath)
			require.NoError(t, err)
			require.Equal(t, fileContent, string(newContent))
			close(done)
		},
	})
	require.NoError(t, err)
	defer watcher.Close()
	require.NoError(t, watcher.Start())
	file, err = os.Create(watchPath)
	require.NoError(t, err)
	_, err = file.WriteString(fileContent)
	require.NoError(t, err)
	require.NoError(t, file.Close())
	select {
	case <-done:
	case <-time.After(1 * time.Second):
		t.Fatal("watch timeout")
	}
	done = make(chan struct{})
	tempPath := filepath.Join(tempDir, "temp")
	require.NoError(t, os.WriteFile(tempPath, []byte(fileContent), 0o644))
	require.NoError(t, os.Rename(tempPath, watchPath))
	select {
	case <-done:
		if !isKqueue() {
			t.Fatal("invalid event")
		}
	case <-time.After(1 * time.Second):
		if isKqueue() {
			t.Fatal("watch timeout")
		}
	}
}

func isKqueue() bool {
	return slices.Contains([]string{"darwin", "ios", "dragonfly", "freebsd", "netbsd", "openbsd"}, runtime.GOOS)
}

func expectCallback(t *testing.T, callbacks <-chan string, path string) {
	t.Helper()
	select {
	case callbackPath := <-callbacks:
		require.Equal(t, path, callbackPath)
	case <-time.After(1 * time.Second):
		t.Fatal("watch timeout")
	}
}

func expectNoCallback(t *testing.T, callbacks <-chan string) {
	t.Helper()
	select {
	case callbackPath := <-callbacks:
		t.Fatal("invalid event: ", callbackPath)
	case <-time.After(500 * time.Millisecond):
	}
}

func TestWatchDirectory(t *testing.T) {
	t.Parallel()
	testWatchDirectory(t, false)
}

func TestWatchDirectoryDirect(t *testing.T) {
	t.Parallel()
	testWatchDirectory(t, true)
}

func testWatchDirectory(t *testing.T, direct bool) {
	watchPath := t.TempDir()
	callbacks := make(chan string, 16)
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:     []string{watchPath},
		Direct:   direct,
		Callback: func(path string) { callbacks <- path },
	})
	require.NoError(t, err)
	defer watcher.Close()
	require.NoError(t, watcher.Start())
	filePath := filepath.Join(watchPath, "file")
	require.NoError(t, os.WriteFile(filePath, []byte("a"), 0o644))
	expectCallback(t, callbacks, watchPath)
	require.NoError(t, os.Rename(filePath, filePath+".new"))
	expectCallback(t, callbacks, watchPath)
	require.NoError(t, os.Remove(filePath+".new"))
	expectCallback(t, callbacks, watchPath)
}

func TestWatchTruncate(t *testing.T) {
	t.Parallel()
	watchPath := filepath.Join(t.TempDir(), "test")
	require.NoError(t, os.WriteFile(watchPath, []byte("Hello world!"), 0o644))
	callbacks := make(chan string, 16)
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:     []string{watchPath},
		Callback: func(path string) { callbacks <- path },
	})
	require.NoError(t, err)
	defer watcher.Close()
	require.NoError(t, watcher.Start())
	require.NoError(t, os.Truncate(watchPath, 0))
	expectCallback(t, callbacks, watchPath)
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Chmod(watchPath, 0o600))
		expectNoCallback(t, callbacks)
	}
}

func TestWatchCleanPath(t *testing.T) {
	t.Parallel()
	tempDir := t.TempDir()
	watchPath := filepath.Join(tempDir, "test")
	callbacks := make(chan string, 16)
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:     []string{watchPath, tempDir + "/./test", tempDir + "/sub/../test"},
		Callback: func(path string) { callbacks <- path },
	})
	require.NoError(t, err)
	defer watcher.Close()
	require.NoError(t, watcher.Start())
	require.NoError(t, os.WriteFile(watchPath, []byte("a"), 0o644))
	expectCallback(t, callbacks, watchPath)
	expectNoCallback(t, callbacks)
}

func TestWatchDescriptors(t *testing.T) { //nolint:paralleltest
	if !isKqueue() {
		t.Skip("kqueue only")
	}
	tempDir := t.TempDir()
	var watchPaths []string
	for i := range 64 {
		path := filepath.Join(tempDir, strconv.Itoa(i))
		require.NoError(t, os.WriteFile(path, nil, 0o644))
		if i%2 == 0 {
			watchPaths = append(watchPaths, path)
		}
	}
	countDescriptors := func() int {
		entries, err := os.ReadDir("/dev/fd")
		require.NoError(t, err)
		return len(entries)
	}
	descriptors := countDescriptors()
	if descriptors <= 3 {
		t.Skip("fdescfs not mounted")
	}
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:     watchPaths,
		Callback: func(string) {},
	})
	require.NoError(t, err)
	require.NoError(t, watcher.Start())
	require.Equal(t, descriptors+len(watchPaths)+2, countDescriptors())
	require.NoError(t, watcher.Close())
	require.Equal(t, descriptors, countDescriptors())
}

func TestStartFailure(t *testing.T) { //nolint:paralleltest
	tempDir := t.TempDir()
	countDescriptors := func() int {
		entries, err := os.ReadDir("/dev/fd")
		require.NoError(t, err)
		return len(entries)
	}
	if runtime.GOOS == "windows" {
		countDescriptors = func() int { return 0 }
	}
	descriptors := countDescriptors()
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path:     []string{filepath.Join(tempDir, "a"), filepath.Join(tempDir, "missing", "b")},
		Callback: func(string) {},
	})
	require.NoError(t, err)
	require.Error(t, watcher.Start())
	require.NoError(t, watcher.Close())
	require.Equal(t, descriptors, countDescriptors())
}
