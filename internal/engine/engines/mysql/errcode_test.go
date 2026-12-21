package mysql

import (
	"errors"
	"fmt"
	"testing"

	mysqlconfig "github.com/go-sql-driver/mysql"
)

func TestErrorCode(t *testing.T) {
	d := &Driver{}
	myErr := &mysqlconfig.MySQLError{Number: 1062, Message: "duplicate entry"}
	for name, err := range map[string]error{"direct": myErr, "wrapped": fmt.Errorf("exec: %w", myErr)} {
		if code, ok := d.ErrorCode(err); !ok || code != "1062" {
			t.Errorf("%s: ErrorCode = %q, %v, want 1062", name, code, ok)
		}
	}
	if code, ok := d.ErrorCode(errors.New("boom")); ok {
		t.Errorf("non-driver error returned code %q", code)
	}
}
