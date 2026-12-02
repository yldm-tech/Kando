package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
)

func main() {
	dir, _ := os.MkdirTemp("", "nonpe")
	workers, _ := strconv.Atoi(os.Args[1])
	rounds, _ := strconv.Atoi(os.Args[2])
	var paths []string
	for i := range 4 {
		p := filepath.Join(dir, fmt.Sprintf("tool%d", i), "tool.exe")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755)
		paths = append(paths, p)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	errs := map[string]int{}
	for w := range workers {
		wg.Go(func() {
			for r := range rounds {
				cmd := exec.Command(paths[(w+r)%len(paths)], "--version")
				cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
				_, err := cmd.CombinedOutput()
				mu.Lock()
				errs[fmt.Sprint(err)]++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	fmt.Println("finished", errs)
}
