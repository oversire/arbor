package events_test

import (
	"testing"
	"time"

	"example.com/sample/events"
)

func TestExported(t *testing.T) {
	_ = events.NewRetention(nil, nil, time.Hour)
}
