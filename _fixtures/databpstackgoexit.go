package main

import (
	"os"
	"runtime"
)

var sink int

func cleanup() {
	sink++
}

func f() {
	w := 0
	defer write(&w)
	if os.Args[1] == "recover-owner" {
		defer catch()
	}
	defer cleanup()

	g(1000, &w) // Position 0
	inner(&w)
	write(&w)
}

func write(p *int) {
	*p++
}

func catch() { recover() }

func inner(p *int) {
	if os.Args[1] == "recover-inner" {
		defer catch()
	}
	defer write(p)
	defer cleanup()
	if os.Args[1] == "goexit" {
		runtime.Goexit()
	}
	panic("unwind")
}

func g(cnt int, p *int) {
	if cnt == 0 {
		*p = 10
		return // Position 1
	}
	g(cnt-1, p)
}

func main() {
	defer catch()
	f()
}
