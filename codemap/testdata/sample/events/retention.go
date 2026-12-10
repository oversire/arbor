// Package events keeps the events of the sample app.
package events

import (
	"context"
	"database/sql"
	"time"

	"example.com/sample/store"
)

const deleteOld = "DELETE FROM events WHERE at < ?"

// Retention deletes old events.
type Retention struct {
	app  store.Appender
	db   *sql.DB
	keep time.Duration
}

// NewRetention makes a Retention that keeps rows for the keep window.
func NewRetention(a store.Appender, db *sql.DB, keep time.Duration) *Retention {
	return &Retention{app: a, db: db, keep: keep}
}

// Loop runs the sweep each hour. It stops when ctx ends.
func (r *Retention) Loop(ctx context.Context) {
	for ctx.Err() == nil {
		_ = r.Run(ctx)
		time.Sleep(time.Hour)
	}
}

// Run deletes events older than the keep window.
// It then adds a sweep row.
func (r *Retention) Run(ctx context.Context) error {
	if _, err := r.db.ExecContext(ctx, deleteOld, time.Now().Add(-r.keep)); err != nil {
		return err
	}
	if _, err := r.db.QueryContext(ctx, "select id from events"); err != nil {
		return err
	}
	return r.app.Append(ctx, store.Event{Kind: "sweep"})
}

// Twice walks two times.
func (r *Retention) Twice() int {
	return r.walk(1) + r.walk(2)
}

func (r *Retention) walk(n int) int {
	if n == 0 {
		return 0
	}
	return r.walk(n - 1)
}

func init() {}

func init() {}
