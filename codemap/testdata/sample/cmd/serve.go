package cmd

import (
	"context"
	"database/sql"
	"time"

	"example.com/sample/events"
	"example.com/sample/lib"
	"example.com/sample/store"
)

// RunServe starts the sample server.
func RunServe() {
	st := store.NewSQLStore("sample.db")
	r := events.NewRetention(st, &sql.DB{}, time.Hour)
	var l lib.List[int]
	l.Add(1)
	go func() { r.Loop(context.Background()) }()
	_ = st.Serve() // the sample ignores the error
}
