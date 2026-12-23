package main

import (
	"cmp"
	"context"
	"errors"
	"log"
	"time"
)

const (
	directoryCheckInterval = 15 * time.Second
	shutdownTimeout        = 10 * time.Second
)

func (db postgres) runDirectory(ctx context.Context, id runID, remaining time.Duration) {
	run, cancel := context.WithTimeout(ctx, remaining)
	defer cancel()
	snapshot, err := readSnapshot(run, db.sources)
	if err == nil {
		_, err = db.publish(run, id, snapshot)
	}
	if err == nil {
		return
	}
	code, ok := errors.AsType[directoryFailure](cmp.Or(directoryContextError(run), err))
	if !ok {
		code = directoryDatabase
	}
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer stop()
	if db.failRun(finish, id, code) != nil {
		log.Print("Directory failure could not be recorded")
	}
}

func (db postgres) directoryWorker(ctx context.Context) {
	ticker := time.NewTicker(directoryCheckInterval)
	defer ticker.Stop()
	var active <-chan struct{}
	for ctx.Err() == nil {
		select {
		case <-active:
			active = nil
		default:
		}
		check, cancel := context.WithTimeout(ctx, directoryCheckInterval)
		id, remaining, err := db.claimDirectory(check, active == nil)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Print("Directory schedule check failed")
		}
		if id != "" {
			done := make(chan struct{})
			active = done
			go func() {
				defer close(done)
				db.runDirectory(ctx, id, remaining)
			}()
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	if active != nil {
		<-active
	}
}
