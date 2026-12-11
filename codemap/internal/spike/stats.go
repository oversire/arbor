// Package spike holds the throwaway probes of the scanner spike (OVERSIRE-807). It does not ship.
package spike

import (
	"slices"
	"time"
)

// Dist is a set of durations with its p50 and p95.
type Dist struct {
	N        int           `json:"n"`
	P50      time.Duration `json:"p50"`
	P95      time.Duration `json:"p95"`
	Max      time.Duration `json:"max"`
	Total    time.Duration `json:"total"`
	P50Human string        `json:"p50_human"`
	P95Human string        `json:"p95_human"`
}

// NewDist sorts a copy of ds and reads the percentiles.
func NewDist(ds []time.Duration) Dist {
	if len(ds) == 0 {
		return Dist{}
	}
	s := slices.Clone(ds)
	slices.Sort(s)
	var total time.Duration
	for _, d := range s {
		total += d
	}
	d := Dist{N: len(s), P50: pct(s, 50), P95: pct(s, 95), Max: s[len(s)-1], Total: total}
	d.P50Human, d.P95Human = d.P50.String(), d.P95.String()
	return d
}

func pct(sorted []time.Duration, p int) time.Duration {
	i := (len(sorted)*p + 99) / 100
	return sorted[max(0, min(len(sorted)-1, i-1))]
}
