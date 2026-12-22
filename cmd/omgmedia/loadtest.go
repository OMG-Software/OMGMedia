//go:build loadtest

package main

import (
	"encoding/json"
	"os"
	"runtime"
	"time"
)

// Only the load test is built with this. It has the server write down now and
// then what can't be seen from outside.
func init() {
	file := os.Getenv("OMGMEDIA_LOADTEST")
	if file == "" {
		return
	}
	go func() {
		for {
			runtime.GC()
			var m runtime.MemStats
			runtime.ReadMemStats(&m)
			data, _ := json.Marshal(map[string]any{"goroutines": runtime.NumGoroutine(), "heap": m.HeapAlloc, "at": time.Now()})
			if os.WriteFile(file+".new", data, 0o600) == nil {
				_ = os.Rename(file+".new", file)
			}
			if stacks, err := os.Create(file + ".stacks"); err == nil {
				buf := make([]byte, 4<<20)
				_, _ = stacks.Write(buf[:runtime.Stack(buf, true)])
				stacks.Close()
			}
			time.Sleep(5 * time.Second)
		}
	}()
}
