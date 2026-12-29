//go:build windows

package main

import (
	"testing"
	"time"
)

func TestGetStateDoesNotDeadlock(t *testing.T) {
	app := &BridgeApp{}
	_ = app.updateCoordinator() // as startup() does
	done := make(chan bridgeViewState, 1)
	go func() { done <- app.GetState() }()
	select {
	case st := <-done:
		t.Logf("GetState returned, update=%+v", st.Update)
	case <-time.After(3 * time.Second):
		t.Fatal("GetState deadlocked")
	}
	checked := make(chan updateViewState, 1)
	go func() { st, err := app.CheckUpdates(); t.Logf("CheckUpdates err=%v", err); checked <- st }()
	select {
	case st := <-checked:
		t.Logf("CheckUpdates returned %+v", st)
	case <-time.After(120 * time.Second):
		t.Fatal("CheckUpdates blocked")
	}
	statusDone := make(chan struct{})
	go func() { app.setStatus("x"); close(statusDone) }()
	select {
	case <-statusDone:
	case <-time.After(3 * time.Second):
		t.Fatal("setStatus blocked: app.mu still held")
	}
}
