package main

import (
	"io"
	"log"
	"os"
	"testing"
)

func TestConfigureServeLoggingRoutesToStdout(t *testing.T) {
	log.SetOutput(io.Discard)
	defer log.SetOutput(os.Stderr)
	configureServeLogging()
	if log.Writer() != os.Stdout {
		t.Fatalf("log writer = %v, want os.Stdout", log.Writer())
	}
}
