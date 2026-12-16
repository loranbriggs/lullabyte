package camera

import (
	"errors"
	"strings"
	"testing"
)

func TestSetMicVolume(t *testing.T) {
	var calls []string
	run := func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		return nil, nil
	}
	if err := SetMicVolume(run, "Device", "Mic", 75); err != nil {
		t.Fatal(err)
	}
	if len(calls) != 1 || calls[0] != "-q -c Device sset Mic 75% cap" {
		t.Errorf("calls: %q", calls)
	}
	calls = nil
	_ = SetMicVolume(run, "Device", "Mic", 250) // clamped
	if calls[0] != "-q -c Device sset Mic 100% cap" {
		t.Errorf("not clamped: %q", calls)
	}
}

func TestSetMicVolumeRetriesWithoutCap(t *testing.T) {
	var calls []string
	run := func(args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if strings.HasSuffix(calls[len(calls)-1], "cap") {
			return []byte("no capture switch"), errors.New("exit 1")
		}
		return nil, nil
	}
	if err := SetMicVolume(run, "Device", "Mic", 50); err != nil {
		t.Fatalf("retry should succeed: %v", err)
	}
	if len(calls) != 2 || calls[1] != "-q -c Device sset Mic 50%" {
		t.Errorf("calls: %q", calls)
	}
}

func TestSetMicVolumeFails(t *testing.T) {
	run := func(args ...string) ([]byte, error) {
		return []byte("Unable to find simple control"), errors.New("exit 1")
	}
	err := SetMicVolume(run, "Device", "Nope", 50)
	if err == nil || !strings.Contains(err.Error(), "Unable to find simple control") {
		t.Errorf("want the amixer message, got %v", err)
	}
}
