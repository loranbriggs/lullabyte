package camera

import "testing"

func TestThrottled(t *testing.T) {
	v, ok := parseThrottled("throttled=0x50005\n")
	if !ok || v != 0x50005 {
		t.Fatalf("parse = %x, %v", v, ok)
	}
	want := "under-voltage now, throttled now, under-voltage has occurred, throttling has occurred"
	if got := DescribeThrottled(v); got != want {
		t.Errorf("got %q", got)
	}
	if DescribeThrottled(0) != "ok" {
		t.Error("zero should be ok")
	}
	if _, ok := parseThrottled("garbage"); ok {
		t.Error("garbage parsed")
	}
}
