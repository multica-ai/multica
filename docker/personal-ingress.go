package main

import (
	"io"
	"log"
	"net"
	"time"
)

// Docker does not publish ports on an internal-only network on every host.
// This ingress forwards bytes to two fixed local services, never to a
// destination supplied by a request. The application has no outbound route.
func listen(addr, target string) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	for {
		client, err := ln.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go func() {
			defer client.Close()
			upstream, err := net.DialTimeout("tcp", target, 5*time.Second)
			if err != nil {
				return
			}
			defer upstream.Close()
			go func() {
				io.Copy(upstream, client)
				upstream.(*net.TCPConn).CloseWrite()
			}()
			io.Copy(client, upstream)
		}()
	}
}

func main() {
	go listen(":8080", "backend:8080")
	listen(":3000", "frontend:3000")
}
