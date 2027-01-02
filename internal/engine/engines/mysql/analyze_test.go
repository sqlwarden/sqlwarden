package mysql

import "testing"

func TestActualMetrics(t *testing.T) {
	good := "-> Filter: (edits.id > 0)  (cost=0.861 rows=3) (actual time=0.00602..0.00764 rows=3 loops=1)\n"
	bad := []string{"-> Filter: (cost=0.861 rows=3)\n" + good, "-> Filter: ('(actual time=1..2 rows=1 loops=1)')  (cost=1 rows=1)", "-> Scan (actual time=1..2 rows=1 loops=0)", "actual time=1..2 rows=1 loops=1"}
	if !validActualPlan(good) {
		t.Fatal("missing actual metrics")
	}
	for _, plan := range bad {
		if validActualPlan(plan) {
			t.Fatal("accepted unverified plan")
		}
	}
}
