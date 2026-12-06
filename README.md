# fswatch

![Test](https://github.com/sagernet/fswatch/actions/workflows/test.yml/badge.svg)
![Lint](https://github.com/sagernet/fswatch/actions/workflows/lint.yml/badge.svg)
[![Go Reference](https://pkg.go.dev/badge/github.com/sagernet/fswatch.svg)](https://pkg.go.dev/github.com/sagernet/fswatch)

fswatch is a simple file watcher to watch file updates correctly, based on kqueue on Apple platforms and BSD, and [fsnotify] on others.

[fsnotify]: https://github.com/fsnotify/fsnotify

Install
---

```bash
go get github.com/sagernet/fswatch
```

Example
---

```go
package main

import (
	"log"

	"github.com/sagernet/fswatch"
)

func main() {
	var watchPath []string
	watchPath = append(watchPath, "/tmp/my_file")
	watcher, err := fswatch.NewWatcher(fswatch.Options{
		Path: watchPath,
		Callback: func(path string) {
			log.Println("file updated: ", path)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer watcher.Close()
	err = watcher.Start()
	if err != nil {
		log.Fatal(err)
	}
	// Block main goroutine forever.
	<-make(chan struct{})
}

```