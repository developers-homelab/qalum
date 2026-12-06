package server

import (
	"net/http"
	"net/http/pprof"
)

// debugMux serves Go's runtime profiles on the debug listener
// (server.debugListen, OBS-008): the index, the named profiles (heap,
// goroutine, allocs, block, mutex, threadcreate), a CPU profile, symbol lookup
// and an execution trace.
//
// /debug/pprof/cmdline is deliberately not mounted: a command line can carry a
// password. The index page still lists it, because net/http/pprof hard-codes
// that list, and the index answers 404 "Unknown profile" for it.
//
// Importing net/http/pprof also registers every handler, cmdline included, on
// http.DefaultServeMux. Nothing in the server serves that mux; serving it
// anywhere would put cmdline back.
func debugMux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)
	return mux
}
