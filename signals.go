package main

import (
	"os"
	"os/signal"
	"sync"
	"syscall"
)

type stopSignals struct {
	stop      <-chan struct{}
	immediate <-chan struct{}
}

type terminationManager struct {
	stopCh        chan struct{}
	shutdownStop  chan struct{}
	firstSignal   chan struct{}
	received      os.Signal
	mu            sync.Mutex
	inShutdown    bool
	stopOnce      sync.Once
	immediateCh   chan struct{}
	immediateOnce sync.Once
	shutdownCh    chan struct{}
	shutdownOnce  sync.Once
	done          chan struct{}
	handler       func(os.Signal, bool)
}

func newTerminationManager(handler func(os.Signal, bool)) *terminationManager {
	tm := &terminationManager{
		stopCh:       make(chan struct{}),
		shutdownStop: make(chan struct{}),
		firstSignal:  make(chan struct{}),
		immediateCh:  make(chan struct{}),
		shutdownCh:   make(chan struct{}),
		done:         make(chan struct{}),
		handler:      handler,
	}
	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go tm.listen(sigCh)
	return tm
}

func (tm *terminationManager) listen(sigCh chan os.Signal) {
	defer close(tm.done)
	defer signal.Stop(sigCh)
	for {
		select {
		case sig := <-sigCh:
			tm.mu.Lock()
			second := tm.received != nil
			if !second {
				tm.received = sig
				close(tm.firstSignal)
			}
			if second || tm.inShutdown {
				tm.stopShutdown()
			}
			handler := tm.handler
			tm.mu.Unlock()
			if handler != nil {
				handler(sig, second)
			}
			if second {
				tm.triggerImmediate()
			} else {
				tm.RequestStop()
			}
		case <-tm.shutdownCh:
			return
		}
	}
}

// setHandler replaces the signal callback, which runs before processes are stopped.
func (tm *terminationManager) setHandler(handler func(os.Signal, bool)) {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.handler = handler
}

// stopShutdown is called with mu held.
func (tm *terminationManager) stopShutdown() {
	select {
	case <-tm.shutdownStop:
	default:
		close(tm.shutdownStop)
	}
}

func (tm *terminationManager) beginShutdown() stopSignals {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	tm.inShutdown = true
	return stopSignals{stop: tm.shutdownStop, immediate: tm.immediateCh}
}

func (tm *terminationManager) setupExitCode() int {
	tm.mu.Lock()
	defer tm.mu.Unlock()
	switch tm.received {
	case syscall.SIGINT:
		return 130
	case syscall.SIGTERM:
		return 143
	default:
		return 0
	}
}

func (tm *terminationManager) triggerImmediate() {
	tm.immediateOnce.Do(func() {
		close(tm.immediateCh)
	})
	tm.RequestStop()
}

func (tm *terminationManager) StopSignals() stopSignals {
	return stopSignals{
		stop:      tm.stopCh,
		immediate: tm.immediateCh,
	}
}

func (tm *terminationManager) RequestStop() {
	tm.stopOnce.Do(func() {
		close(tm.stopCh)
	})
}

func (tm *terminationManager) triggerShutdown() {
	tm.shutdownOnce.Do(func() {
		close(tm.shutdownCh)
	})
}

func (tm *terminationManager) Shutdown() {
	tm.RequestStop()
	tm.triggerShutdown()
	<-tm.done
}
