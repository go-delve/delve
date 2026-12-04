package proc

// WrapGMemory replaces g's underlying memory reader with wrap(mem) for testing
// and returns a function that restores the original memory reader.
func WrapGMemory(g *G, wrap func(MemoryReadWriter) MemoryReadWriter) func() {
	orig := g.variable.mem
	g.variable.mem = wrap(orig)
	return func() {
		g.variable.mem = orig
	}
}
