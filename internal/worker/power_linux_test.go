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

func TestLinuxPowerReleasesBatteryHoldWhenMainsReturns(t *testing.T) {
	supplies := fstest.MapFS{
		"AC/type":     {Data: []byte("Mains")},
		"AC/online":   {Data: []byte("0")},
		"BAT0/type":   {Data: []byte("Battery")},
		"BAT0/status": {Data: []byte("Discharging")},
	}
	var s sample
	s.updatePower(linuxPower(supplies))
	if s.Battery == nil || !*s.Battery {
		t.Fatal("expected a battery hold while unplugged")
	}
	supplies["BAT0/status"].Data = []byte("Unknown")
	s.updatePower(linuxPower(supplies))
	if s.Battery == nil || !*s.Battery {
		t.Fatal("released the battery hold without confirmation of mains power")
	}
	supplies["AC/online"].Data = []byte("1")
	s.updatePower(linuxPower(supplies))
	if s.Battery == nil || *s.Battery {
		t.Fatal("kept the battery hold after mains power returned")
	}
	supplies["BAT0/status"].Data = []byte("Discharging")
	if battery, _ := linuxPower(supplies); battery == nil || !*battery {
		t.Fatal("ignored a discharging battery with the adapter online")
	}
}

func TestLinuxPowerReleasesBatteryHoldOnSystemUSB(t *testing.T) {
	for _, tc := range []struct {
		port, scope, online, status string
		hold                        bool
	}{
		{"USB", "Device", "1", "Charging", true},
		{"USB", "Unknown", "1", "", true},
		{"USB", "", "1", "Charging", true},
		{"USB", "System", "1", "", false},
		{"USB", "System", "2", "", false},
		{"CROS_USBPD_CHARGER0", "", "1", "Not charging", true},
		{"CROS_USBPD_CHARGER0", "", "1", "Charging", false},
	} {
		supplies := fstest.MapFS{
			"BAT0/type":         {Data: []byte("Battery")},
			"BAT0/status":       {Data: []byte("Unknown")},
			tc.port + "/type":   {Data: []byte("USB")},
			tc.port + "/online": {Data: []byte(tc.online)},
			tc.port + "/status": {Data: []byte(tc.status)},
		}
		if tc.scope != "" {
			supplies[tc.port+"/scope"] = &fstest.MapFile{Data: []byte(tc.scope)}
		}
		var s sample
		s.updatePower(powerLabel(true, 57))
		s.updatePower(linuxPower(supplies))
		if s.Battery == nil || *s.Battery != tc.hold {
			t.Errorf("unexpected battery hold for %+v", tc)
		}
	}
}
