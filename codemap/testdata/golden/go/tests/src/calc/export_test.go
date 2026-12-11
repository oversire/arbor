package calc_test

import (
	"testing"

	"example.com/tests/calc"
)

func TestDouble(t *testing.T) {
	if calc.Double(2) != 4 {
		t.Fatal("double")
	}
}
