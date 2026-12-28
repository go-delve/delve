package main

import "os"

func read(p *int) int {
	return *p
}

func readAfterCall(p *int) int {
	n := 1
	v := read(&n)
	return *p + v
}

func caller(id int) int {
	if len(os.Args) > 1 {
		v := readAfterCall(nil)
		return v + id
	}
	v := read(nil)
	return v + id
}

func main() {
	println(caller(42))
}
