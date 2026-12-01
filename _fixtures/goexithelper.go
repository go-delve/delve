package main

import "runtime"

var n int

func helper() {
	n++
}

func cleanup() {
	helper()
}

func main() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cleanup()
		runtime.Goexit()
	}()
	<-done
}
