package main

import (
	"io"
	"os"
	"strings"
	"testing"
)

func captureStdio(t *testing.T, fn func()) (stdout, stderr string) {
	t.Helper()
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatalf("stdout pipe: %v", err)
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		t.Fatalf("stderr pipe: %v", err)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outW, errW
	defer func() {
		os.Stdout, os.Stderr = oldOut, oldErr
	}()
	fn()
	outW.Close()
	errW.Close()
	outBytes, _ := io.ReadAll(outR)
	errBytes, _ := io.ReadAll(errR)
	outR.Close()
	errR.Close()
	return string(outBytes), string(errBytes)
}

func TestRunDoctorUsageExitCode(t *testing.T) {
	_, stderr := captureStdio(t, func() {
		if got := runDoctor(nil); got != 2 {
			t.Errorf("runDoctor(nil) = %d, want 2", got)
		}
		if got := runDoctor([]string{""}); got != 2 {
			t.Errorf("runDoctor(empty) = %d, want 2", got)
		}
	})
	if !strings.Contains(stderr, "usage: mc-gost doctor") {
		t.Errorf("stderr = %q, want usage message", stderr)
	}
}

func TestRunDoctorInvalidDomainExitCode(t *testing.T) {
	var code int
	stdout, stderr := captureStdio(t, func() {
		code = runDoctor([]string{"127.0.0.1"})
	})
	if code != 1 {
		t.Fatalf("runDoctor invalid domain = %d, want 1", code)
	}
	if !strings.Contains(stdout, "IP literals are not allowed") {
		t.Errorf("stdout = %q, want validation summary", stdout)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}
}
