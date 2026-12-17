package main

import (
	"context"
	"testing"
	"testing/synctest"
)

func TestReconnectBarrier(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		done := make(chan struct{})
		ctx, cancel := context.WithCancel(t.Context())
		result := make(chan bool, 2)
		go func() { result <- waitDisconnect(ctx, done) }()
		go func() { result <- waitDisconnect(t.Context(), done) }()
		synctest.Wait()
		if len(result) != 0 || !waitDisconnect(t.Context(), nil) {
			t.Fatal("disconnect must gate only its own host")
		}
		cancel()
		if <-result {
			t.Fatal("closed tab reopened")
		}
		close(done)
		if !<-result {
			t.Fatal("reconnect did not resume")
		}
	})
}
