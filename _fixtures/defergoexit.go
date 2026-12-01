package main

import (
	"runtime"
	"sync"
)

var n = 0

func sampleFunction() {
	n++
}

func sampleFunctionArg(x int) {
	n += x
}

func failNow() {
	runtime.Goexit()
}

func goexitDirect(wg *sync.WaitGroup) {
	defer wg.Done()
	defer sampleFunction()
	sampleFunction()
	runtime.Goexit()
}

func goexitIndirect(wg *sync.WaitGroup) {
	defer wg.Done()
	defer sampleFunctionArg(2)
	sampleFunctionArg(1)
	failNow()
}

func goexitClosure(wg *sync.WaitGroup) {
	defer wg.Done()
	defer func() {
		n++
	}()
	failNow()
}

func callSample() {
	sampleFunction()
}

func goexitInnerHelper() {
	defer callSample()
	runtime.Goexit()
}

func goexitNestedHelper(wg *sync.WaitGroup) {
	defer wg.Done()
	defer sampleFunction()
	goexitInnerHelper()
}

func main() {
	var wg sync.WaitGroup
	wg.Add(1)
	go goexitDirect(&wg)
	wg.Wait()
	wg.Add(1)
	go goexitIndirect(&wg)
	wg.Wait()
	wg.Add(1)
	go goexitClosure(&wg)
	wg.Wait()
	wg.Add(1)
	go goexitNestedHelper(&wg)
	wg.Wait()
}
