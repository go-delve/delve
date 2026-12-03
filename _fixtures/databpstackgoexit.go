package main

import (
	"fmt"
	"runtime"
	"sync"
)

var sink int

func cleanup() {
	sink++
}

func f(wg *sync.WaitGroup) {
	defer wg.Done()
	defer cleanup()
	w := 0

	g(1000, &w) // Position 0
	runtime.Goexit()
}

func g(cnt int, p *int) {
	if cnt == 0 {
		*p = 10
		return // Position 1
	}
	g(cnt-1, p)
}

func main() {
	var wg sync.WaitGroup
	wg.Add(1)
	go f(&wg)
	wg.Wait()
	fmt.Printf("done %d\n", sink)
}
