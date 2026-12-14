package main

import "testing"

func TestWebAuthShape(t *testing.T) {
	for _, ok := range []string{"AbCdEf0123456789xyzQ", "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"} {
		if !webAuthShape.MatchString(ok) {
			t.Errorf("rejected %q", ok)
		}
	}
	for _, bad := range []string{"", "short", "has space 0123456789abc", "semi;colon0123456789abc", "<script>0123456789abcdef"} {
		if webAuthShape.MatchString(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
}
