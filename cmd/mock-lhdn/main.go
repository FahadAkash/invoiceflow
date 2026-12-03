package main

import (
	"log/slog"
	"os"

	"invoiceflow/internal/mocklhdn"
)

func main() {
	addr := os.Getenv("HTTP_ADDR")
	if addr == "" {
		addr = ":8090"
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	srv := mocklhdn.NewServer()
	log.Info("mock-lhdn listening", "addr", addr)
	if err := srv.Echo().Start(addr); err != nil {
		log.Error("mock-lhdn stopped", "err", err)
		os.Exit(1)
	}
}
