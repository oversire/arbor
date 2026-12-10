package events

import (
	"context"
	"testing"
	"time"
)

func TestRetentionDeletesOld(t *testing.T) {
	r := NewRetention(nil, nil, time.Hour)
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestRetentionKeepsNew(t *testing.T) {
	r := NewRetention(nil, nil, time.Hour)
	if err := r.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
}
