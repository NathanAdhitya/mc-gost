package main

import (
	"context"
	"fmt"
	"os"

	"mc-gost/internal/doctor"
)

func runDoctor(args []string) int {
	if len(args) != 1 || args[0] == "" {
		fmt.Fprintln(os.Stderr, "usage: mc-gost doctor <game-hostname>")
		return 2
	}
	res, err := doctor.RunWithDefaults(context.Background(), args[0])
	fmt.Print(doctor.Print(res))
	// Secrets are never printed; Result.Key is already masked.
	if err != nil {
		return 1
	}
	return 0
}
