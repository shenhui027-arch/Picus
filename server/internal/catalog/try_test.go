package catalog

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestRunTryTimeout(t *testing.T) {
	release, finished := make(chan struct{}), make(chan struct{})
	value, err := RunTry(time.Millisecond, func() (any, error) {
		defer close(finished)
		<-release
		return "finished", nil
	})
	close(release)
	<-finished
	if value != nil || !errors.Is(err, ErrTryTimeout) {
		t.Fatalf("got %v, %v", value, err)
	}
}

func TestRunTryPanic(t *testing.T) {
	value, err := RunTry(time.Second, func() (any, error) {
		panic("trial panic")
	})
	if value != nil || err == nil || !strings.Contains(err.Error(), "trial panic") {
		t.Fatalf("got %v, %v", value, err)
	}
}
