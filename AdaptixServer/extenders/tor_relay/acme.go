package main

import "net/http"

// httpServer serves the ACME http-01 challenge handler on port 80.
func httpServer(h http.Handler) error {
	srv := &http.Server{Addr: ":80", Handler: h, ReadHeaderTimeout: 1e9}
	return srv.ListenAndServe()
}
