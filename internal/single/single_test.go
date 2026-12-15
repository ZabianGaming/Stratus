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

func TestHeldSeesALockWithoutTakingIt(t *testing.T) {
	name := fmt.Sprintf("pcs-test-held-%d", time.Now().UnixNano())
	if Held(name) {
		t.Fatal("held before anyone took it")
	}
	rel, err := Acquire(name)
	if err != nil {
		t.Fatal(err)
	}
	if !Held(name) {
		t.Fatal("not seen while held")
	}
	rel()
	if Held(name) {
		t.Fatal("still held after release")
	}
}
