package main

import (
	"fmt"
	"net"
	"net/http"
	"os"
)

func protect(b []byte, save bool) ([]byte, error) {
	if os.Getenv("MAGIS_LOCAL_TEST") != "yes" {
		return nil, fmt.Errorf("Windows required")
	}
	return b, nil
}
func connect(srv *http.Server, key string) {
	if os.Getenv("MAGIS_LOCAL_TEST") != "yes" {
		failed(srv, fmt.Errorf("Windows only"))
		return
	}
	l, e := net.Listen("tcp4", "127.0.0.1:39174")
	if e != nil {
		failed(srv, e)
		return
	}
	mu.Lock()
	network.Link = "http://127.0.0.1:39174/"
	network.Online = true
	mu.Unlock()
	failed(srv, srv.Serve(l))
}
func desktop(url string)                          { fmt.Println(url); go reportHealthy(); select {} }
func choosePath(typ, prop string) ([]byte, error) { return nil, fmt.Errorf("Windows only") }
func openTailscale(address string)                {}
