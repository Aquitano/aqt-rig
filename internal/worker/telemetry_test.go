package worker

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shirou/gopsutil/v4/sensors"
)

func TestAPendingRebootIsSentOnlyWhileItsMarkerExists(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "reboot-required")
	noSensors := func(context.Context, string, ...string) ([]byte, error) { return nil, errors.New("no sensors") }
	c := collector{run: noSensors, rebootMarker: marker}
	sent := func() bool {
		readings, err := c.collect(t.Context(), dir, false)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(readings)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(string(data), `"rebootRequired":true`)
	}
	if sent() {
		t.Fatal("a reboot is pending without the marker")
	}
	writeFile(t, marker, "")
	if !sent() {
		t.Fatal("the marker did not reach the heartbeat")
	}
}

func TestTheCPUTemperatureIsThePackageOrTheHottestCPUSensor(t *testing.T) {
	type reading = sensors.TemperatureStat
	for name, tc := range map[string]struct {
		readings []reading
		want     float64
	}{
		"Intel on Linux":                {[]reading{{SensorKey: "coretemp_package_id_0", Temperature: 61}, {SensorKey: "coretemp_core_0", Temperature: 55}, {SensorKey: "coretemp_core_7", Temperature: 70}}, 61},
		"AMD on Linux":                  {[]reading{{SensorKey: "k10temp_tccd1", Temperature: 75}, {SensorKey: "k10temp_tctl", Temperature: 72}}, 72},
		"AMD Zen 1 with an offset Tctl": {[]reading{{SensorKey: "k10temp_tctl", Temperature: 82}, {SensorKey: "k10temp_tdie", Temperature: 55}}, 55},
		"Raspberry Pi":                  {[]reading{{SensorKey: "cpu_thermal", Temperature: 48.25}}, 48.3},
		"Apple Silicon": {[]reading{
			{SensorKey: "pACC MTR Temp Sensor2", Temperature: 45},
			{SensorKey: "eACC MTR Temp Sensor0", Temperature: 41},
			{SensorKey: "GPU MTR Temp Sensor1", Temperature: 50},
			{SensorKey: "NAND CH0 temp", Temperature: 30},
		}, 45},
		"Intel Mac without a die diode": {[]reading{{SensorKey: "TA0P", Temperature: 30}, {SensorKey: "TC0D"}, {SensorKey: "TC0P", Temperature: 52}}, 52},
		"no CPU sensor":                 {[]reading{{SensorKey: "acpitz", Temperature: 40}, {SensorKey: "nvme_composite", Temperature: 35}}, 0},
	} {
		got := cpuTemperature(tc.readings)
		if tc.want == 0 && got != nil || tc.want != 0 && (got == nil || *got != tc.want) {
			t.Errorf("%s: CPU temperature %v, want %v", name, got, tc.want)
		}
	}
}
