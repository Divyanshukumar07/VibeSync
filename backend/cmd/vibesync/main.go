package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"vibesync/internal/compat"
	"vibesync/internal/discovery"
	"vibesync/internal/logs"
	"vibesync/internal/room"
	"vibesync/internal/server"
)

func main() {
	port := flag.Int("port", 8787, "HTTP and WebSocket port")
	web := flag.String("web", "frontend/dist", "built frontend directory")
	flag.Parse()
	logger, logErr := logs.Open()
	if logErr != nil {
		logger = nil
		log.Print("Operational logging unavailable.")
	}
	if *port < 1 || *port > 65535 {
		log.Fatal("Choose a port from 1 to 65535.")
	}
	if _, err := os.Stat(filepath.Join(*web, "index.html")); err != nil {
		log.Fatal("Build the frontend first: ", err)
	}
	links := server.Addresses(*port)
	compatEngine := compat.Open()
	defer compatEngine.Close()
	rooms := &room.Store{Logger: logger, Compat: compatEngine}
	handler := server.New(rooms, http.FileServer(http.Dir(*web)), links)
	srv := server.HTTPServer(*port, handler)
	listener, err := net.Listen("tcp4", srv.Addr)
	if err != nil {
		logger.Record(logs.ServiceError)
		log.Fatal(err)
	}
	closeDiscovery, discoveryErr := discovery.Start(*port, rooms.MatchesCode)
	defer closeDiscovery()
	if discoveryErr != nil {
		logger.Record(logs.ServiceError)
		fmt.Println(discoveryErr)
	}
	fmt.Printf("VibeSync host   http://localhost:%d\n", *port)
	for _, link := range links {
		fmt.Println("Guest address ", link)
	}
	fmt.Println("Press Ctrl+C to stop and discard the room.")
	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		logger.Record(logs.ServiceError)
		log.Fatal(err)
	}
}
