package single

import (
	"fmt"
	"testing"
	"time"
)

func TestSecondInstanceIsRefusedUntilReleased(t *testing.T) {
	name := fmt.Sprintf("pcs-test-%d", time.Now().UnixNano())
	rel, err := Acquire(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Acquire(name); err != ErrRunning {
		t.Fatalf("second acquire: %v", err)
	}
	rel()
	rel2, err := Acquire(name)
	if err != nil {
		t.Fatalf("acquire after release: %v", err)
	}
	rel2()
}
