package worker

import (
	"testing"
	"testing/fstest"
)

func TestLinuxPowerChecksBothBatteries(t *testing.T) {
	supplies := fstest.MapFS{
		"BAT0/type":   {Data: []byte("Battery")},
		"BAT1/type":   {Data: []byte("Battery")},
		"BAT1/status": {Data: []byte("Not charging")},
	}
	if battery, _ := linuxPower(supplies); battery != nil {
		t.Fatal("inferred AC from the idle battery while BAT0 was unreadable")
	}
	supplies["BAT0/status"] = &fstest.MapFile{Data: []byte("Full")}
	supplies["BAT1/status"] = &fstest.MapFile{Data: []byte("Discharging")}
	if battery, _ := linuxPower(supplies); battery == nil || !*battery {
		t.Fatal("missed discharge on BAT1")
	}
	supplies["BAT0/status"] = &fstest.MapFile{Data: []byte("Charging")}
	supplies["BAT1/present"] = &fstest.MapFile{Data: []byte("0")}
	delete(supplies, "BAT1/status")
	if battery, _ := linuxPower(supplies); battery == nil || *battery {
		t.Fatal("the empty BAT1 slot hid the return to AC")
	}
}
