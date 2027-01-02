package postgres

import "testing"

func TestActualMetrics(t *testing.T) {
	good := `[{"Plan":{"Node Type":"Result","Actual Rows":0,"Actual Loops":1,"Actual Total Time":0.001},"Execution Time":0.03}]`
	bad := []string{`[{"Plan":{"Node Type":"Seq Scan","Plan Rows":5}}]`, `[{"Execution Time":1,"Plan":{"Node Type":"Result","Actual Rows":1}}]`, good + "[]", "null"}
	if !validActualPlan(good) {
		t.Fatal("missing actual metrics")
	}
	for _, plan := range bad {
		if validActualPlan(plan) {
			t.Fatal("accepted unverified plan")
		}
	}
}
