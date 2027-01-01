package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"vibesync/internal/compat"
	"vibesync/internal/discovery"
	"vibesync/internal/logs"
	"vibesync/internal/room"
	"vibesync/internal/secure"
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
	rooms := &room.Store{Logger: logger, Compat: compatEngine}
	secureMgr := secure.Open(secure.Options{
		Logger:          logger,
		ConflictProbeFn: discovery.FindHostnameConflicts,
		ACMEIssuer:      secure.NewLegoACMEAdapter(secure.LegoOptions{}),
	})
	handler := server.NewSecure(rooms, http.FileServer(http.Dir(*web)), links, secureMgr)
	secureMgr.SetHandler(handler)
	secureMgr.StartRenewalScheduler()
	srv := server.HTTPServer(*port, handler)
	listener, err := net.Listen("tcp4", srv.Addr)
	if err != nil {
		logger.Record(logs.ServiceError)
		compatEngine.Close()
		log.Fatal(err)
	}
	closeDiscovery, discoveryErr := discovery.StartSecure(*port, rooms.MatchesCode, secureMgr.HostAdvert)
	if discoveryErr != nil {
		logger.Record(logs.ServiceError)
		fmt.Println(discoveryErr)
	}
	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			closeDiscovery()
			secureMgr.Close()
			rooms.CloseForShutdown()
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			if err := srv.Shutdown(ctx); err != nil {
				_ = srv.Close()
			}
			compatEngine.Close()
		})
	}
	defer shutdown()

	sigCtx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSig()
	go func() {
		<-sigCtx.Done()
		fmt.Println("\nClosing VibeSync — cleaning temporary movie files...")
		shutdown()
	}()

	fmt.Printf("VibeSync host   http://localhost:%d\n", *port)
	for _, link := range links {
		fmt.Println("Guest address ", link)
	}
	fmt.Println("Press Ctrl+C to stop and discard the room.")
	if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
		logger.Record(logs.ServiceError)
		shutdown()
		log.Fatal(err)
	}
}
