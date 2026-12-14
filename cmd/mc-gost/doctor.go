package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"mc-gost/internal/doctor"
)

func runDoctor(args []string) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(os.Stderr, "usage: mc-gost doctor <game-hostname>")
		return 2
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	res, err := doctor.Run(ctx, args[0], doctor.Options{CheckDNSFilter: true})
	fmt.Print(doctor.Print(res))
	// Secrets are never printed; Result.Key is already masked.
	if err != nil {
		return 1
	}
	return 0
}
