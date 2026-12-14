package worker

import (
	"context"
	"fmt"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/disk"
	"github.com/shirou/gopsutil/v4/mem"
	network "github.com/shirou/gopsutil/v4/net"
	"github.com/shirou/gopsutil/v4/sensors"

	"github.com/Aquitano/aqt-rig/internal/command"
)

type sample struct {
	OS       string   `json:"os"`
	System   string   `json:"system"`
	Arch     string   `json:"arch"`
	Chip     string   `json:"chip"`
	Cores    int      `json:"cores"`
	CPU      *float64 `json:"cpu"`
	Memory   float64  `json:"memory"`
	RAM      float64  `json:"ram"`
	GPU      *float64 `json:"gpu"`
	GPUFan   *float64 `json:"gpuFan"`
	CPUTemp  *float64 `json:"cpuTemp"`
	GPUTemp  *float64 `json:"gpuTemp"`
	Battery  *bool    `json:"battery"`
	Power    *string  `json:"power"`
	Received *float64 `json:"received"`
	Sent     *float64 `json:"sent"`
	Read     *float64 `json:"read"`
	Write    *float64 `json:"write"`
	Volume   string   `json:"volume"`
	Free     float64  `json:"free"`
	Total    float64  `json:"total"`
}

type counters struct {
	at      time.Time
	in, out uint64
}

func (c *counters) rates(now time.Time, in, out uint64) (*float64, *float64) {
	last := *c
	*c = counters{at: now, in: in, out: out}
	if last.at.IsZero() || !now.After(last.at) || last.in > in || last.out > out {
		return nil, nil
	}
	scale := 1024 * now.Sub(last.at).Seconds()
	return new(tenths(float64(in-last.in) / scale)), new(tenths(float64(out-last.out) / scale))
}

type collector struct {
	sample
	disk, net           counters
	nextIO, nextSensors time.Time
	run                 command.Runner
}

func (c *collector) collect(ctx context.Context, volume string, checkPower bool) (sample, error) {
	const gib = 1 << 30
	if c.OS == "" {
		c.OS, c.Arch, c.Cores, c.Chip = runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.GOARCH
		if c.OS == "darwin" {
			c.OS = "mac"
		}
		c.System = runtime.GOOS + " " + runtime.GOARCH
		if chips, err := cpu.InfoWithContext(ctx); err == nil && len(chips) > 0 && strings.TrimSpace(chips[0].ModelName) != "" {
			c.Chip = strings.TrimSpace(chips[0].ModelName)
		}
	}
	space, err := disk.UsageWithContext(ctx, volume)
	if err != nil {
		return sample{}, fmt.Errorf("read disk: %w", err)
	}
	ram, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil {
		return sample{}, fmt.Errorf("read memory: %w", err)
	}
	// Free space rounds down and capacity up, so the hub never sees more room than the disk reserve allows,
	// nor a capacity of zero.
	c.Volume = volume
	c.Total, c.Free = math.Ceil(float64(space.Total)/gib*100)/100, math.Floor(float64(space.Free)/gib*100)/100
	c.Memory, c.RAM = hundredths(float64(ram.Total)/gib), tenths(ram.UsedPercent)
	c.CPU = nil
	if load, err := cpu.PercentWithContext(ctx, 0, false); err == nil && len(load) > 0 {
		c.CPU = new(tenths(load[0]))
	}
	now := time.Now()
	if now.After(c.nextIO) {
		c.readIO(ctx, now)
		c.nextIO = now.Add(10 * time.Second)
	}
	if sensorsDue := now.After(c.nextSensors); sensorsDue || checkPower {
		probe, cancel := context.WithTimeout(ctx, 3*time.Second)
		c.updatePower(power(probe, c.run))
		if sensorsDue {
			c.readSensors(probe)
			c.nextSensors = now.Add(30 * time.Second)
		}
		cancel()
	}
	return c.sample, nil
}

func (c *collector) readIO(ctx context.Context, now time.Time) {
	c.Received, c.Sent, c.Read, c.Write = nil, nil, nil, nil
	if net, err := network.IOCountersWithContext(ctx, false); err == nil && len(net) != 0 {
		c.Received, c.Sent = c.net.rates(now, net[0].BytesRecv, net[0].BytesSent)
	}
	if read, written, ok := diskIO(ctx); ok {
		c.Read, c.Write = c.disk.rates(now, read, written)
	}
}

func (c *collector) readSensors(ctx context.Context) {
	c.CPUTemp, c.GPUTemp, c.GPU, c.GPUFan = nil, nil, nil, nil
	// Windows reports ACPI thermal zones via WMI, with no reliable mapping to a CPU or GPU.
	if runtime.GOOS != "windows" {
		temperatures, _ := sensors.TemperaturesWithContext(ctx)
		for _, sensor := range temperatures {
			key := strings.ToLower(sensor.SensorKey)
			switch {
			case strings.Contains(key, "cpu"), strings.Contains(key, "coretemp"), strings.Contains(key, "k10temp"):
				c.CPUTemp = new(tenths(sensor.Temperature))
			case strings.Contains(key, "gpu"):
				c.GPUTemp = new(tenths(sensor.Temperature))
			}
		}
	}
	raw, err := c.run(ctx, "nvidia-smi", "--query-gpu=utilization.gpu,temperature.gpu,fan.speed", "--format=csv,noheader,nounits")
	if err != nil {
		return
	}
	first, _, _ := strings.Cut(string(raw), "\n")
	if fields := strings.Split(first, ","); len(fields) == 3 {
		c.GPU, c.GPUTemp, c.GPUFan = reading(fields[0]), reading(fields[1]), reading(fields[2])
	}
}

// The hub shows a tenth at most, and each extra digit is sent every five seconds.
func tenths(x float64) float64 { return math.Round(x*10) / 10 }

func hundredths(x float64) float64 { return math.Round(x*100) / 100 }

func reading(text string) *float64 {
	if n, err := strconv.Atoi(strings.TrimSpace(text)); err == nil && n >= 0 && n <= 100 {
		return new(float64(n))
	}
	return nil
}

func (s *sample) updatePower(battery *bool, label *string) {
	s.Power = label
	// A failed probe cannot confirm that a laptop is back on AC.
	if battery == nil && s.Battery != nil && *s.Battery {
		return
	}
	s.Battery = battery
}

func powerLabel(battery bool, percent int) (*bool, *string) {
	label := "AC"
	if battery {
		label = "Battery"
	}
	if percent >= 0 && percent <= 100 {
		label += fmt.Sprintf(" · %d%%", percent)
	}
	return &battery, &label
}
