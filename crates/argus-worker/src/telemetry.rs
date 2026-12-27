//! The readings of the machine in a heartbeat.

use std::io;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use rig_system::{Call, Programs};
use rig_worker::protocol::{Sample, label};
use sysinfo::{Components, CpuRefreshKind, MemoryRefreshKind, System};

use crate::power::{self, Power};

const GIB: f64 = (1_u64 << 30) as f64;
const IO_EVERY: Duration = Duration::from_secs(10);
const SENSORS_EVERY: Duration = Duration::from_secs(30);
const PROBE: Duration = Duration::from_secs(3);
/// Debian and Ubuntu create this file when an installed update needs a reboot. No other system has it.
const REBOOT_MARKER: &str = "/var/run/reboot-required";

#[derive(Debug, thiserror::Error)]
pub enum TelemetryError {
    #[error("read disk {path}: {source}")]
    Disk { path: PathBuf, source: io::Error },
    #[error("read memory: {0}")]
    Memory(String),
}

/// Reads the machine and keeps what a rate or the next reading needs.
pub struct Collector {
    system: Option<System>,
    has_cpu_base: bool,
    sample: Sample,
    disk: Counters,
    net: Counters,
    next_io: Option<Instant>,
    next_sensors: Option<Instant>,
}

impl Collector {
    pub fn new() -> Self {
        let os = if cfg!(target_os = "macos") { "mac" } else { std::env::consts::OS };
        let arch = match std::env::consts::ARCH {
            "x86_64" => "amd64",
            "aarch64" => "arm64",
            other => other,
        };
        let go_os = if cfg!(target_os = "macos") { "darwin" } else { os };
        let cores = std::thread::available_parallelism().map_or(1, usize::from);
        let sample = Sample {
            os: os.into(),
            system: format!("{go_os} {arch}"),
            arch: arch.into(),
            chip: arch.into(),
            cores: u32::try_from(cores).unwrap_or(u32::MAX),
            ..Sample::default()
        };
        Self {
            system: None,
            has_cpu_base: false,
            sample,
            disk: Counters::default(),
            net: Counters::default(),
            next_io: None,
            next_sensors: None,
        }
    }

    /// Reads what is due. `needs_power` asks for the power source each time, since it decides whether
    /// the machine takes jobs.
    pub fn collect(
        &mut self,
        volume: &Path,
        needs_power: bool,
        programs: &dyn Programs,
    ) -> Result<Sample, TelemetryError> {
        let disk = |source| TelemetryError::Disk { path: volume.into(), source };
        let space = fs4::statvfs(volume).map_err(disk)?;
        self.read_system()?;
        // Free space rounds down and capacity up, so the Hub never sees more room than the disk
        // reserve allows, nor a capacity of zero.
        self.sample.volume = label(&volume.to_string_lossy()).text.into();
        self.sample.total = (space.total_space() as f64 / GIB * 100.0).ceil() / 100.0;
        self.sample.free = (space.available_space() as f64 / GIB * 100.0).floor() / 100.0;
        self.sample.reboot_required = Path::new(REBOOT_MARKER).exists();
        let now = Instant::now();
        let is_due = |next: Option<Instant>| next.is_none_or(|next| now > next);
        if is_due(self.next_io) {
            (self.sample.received, self.sample.sent) = self.net.rates(now, network_io());
            (self.sample.read, self.sample.write) = self.disk.rates(now, disk_io());
            self.next_io = Some(now + IO_EVERY);
        }
        let sensors_are_due = is_due(self.next_sensors);
        if sensors_are_due || needs_power {
            keep_battery(&mut self.sample, power::read(programs, PROBE));
        }
        if sensors_are_due {
            self.read_sensors(programs);
            self.next_sensors = Some(now + SENSORS_EVERY);
        }
        Ok(self.sample.clone())
    }

    fn read_system(&mut self) -> Result<(), TelemetryError> {
        let system = match &mut self.system {
            Some(system) => system,
            none => {
                let new =
                    System::new().map_err(|error| TelemetryError::Memory(error.to_string()))?;
                none.insert(new)
            }
        };
        system.refresh_memory_specifics(MemoryRefreshKind::nothing().with_ram());
        let total = system.total_memory();
        if total == 0 {
            return Err(TelemetryError::Memory("the system names no size".into()));
        }
        let used = total.saturating_sub(system.available_memory());
        self.sample.memory = (total as f64 / GIB * 100.0).round() / 100.0;
        self.sample.ram = tenths(used as f64 / total as f64 * 100.0);
        if self.has_cpu_base {
            system.refresh_cpu_usage();
            self.sample.cpu = Some(tenths(system.global_cpu_usage().into()));
        } else {
            system.refresh_cpu_list(CpuRefreshKind::nothing().with_usage());
            let brand = system.cpus().first().map_or("", |cpu| cpu.brand());
            let chip = label(brand).text;
            if !chip.is_empty() {
                self.sample.chip = chip.into();
            }
            self.has_cpu_base = true;
        }
        Ok(())
    }

    fn read_sensors(&mut self, programs: &dyn Programs) {
        let sample = &mut self.sample;
        (sample.cpu_temp, sample.gpu_temp, sample.gpu, sample.gpu_fan) = (None, None, None, None);
        // Windows reports thermal zones that nothing maps to a CPU or GPU.
        if !cfg!(windows) {
            let components = Components::new_with_refreshed_list();
            let readings: Vec<_> = components
                .iter()
                .flatten()
                .filter_map(|sensor| {
                    let degrees = f64::from(sensor.temperature()?);
                    Some((sensor.label().to_lowercase(), degrees))
                })
                .collect();
            sample.cpu_temp = cpu_temperature(&readings);
            let gpu = readings.iter().rfind(|(name, _)| name.contains("gpu"));
            sample.gpu_temp = gpu.map(|(_, degrees)| tenths(*degrees));
        }
        let query = [
            "--query-gpu=utilization.gpu,temperature.gpu,fan.speed",
            "--format=csv,noheader,nounits",
        ];
        let call = Call::new("nvidia-smi", query).within(Some(PROBE));
        let Ok(answer) = programs.run(&call) else { return };
        let answer = String::from_utf8_lossy(&answer);
        let fields: Vec<_> = answer.lines().next().unwrap_or_default().split(',').collect();
        if let [gpu, temperature, fan] = fields[..] {
            sample.gpu = reading(gpu);
            sample.gpu_temp = reading(temperature);
            sample.gpu_fan = reading(fan);
        }
    }
}

/// A failed reading cannot say that a laptop is back on AC.
fn keep_battery(sample: &mut Sample, power: Option<Power>) {
    let was_on_battery = sample.battery == Some(true);
    sample.power = power.as_ref().map(Power::label);
    sample.battery = match power {
        Some(power) => Some(power.on_battery),
        None => was_on_battery.then_some(true),
    };
}

fn reading(text: &str) -> Option<f64> {
    text.trim().parse::<u8>().ok().filter(|percent| *percent <= 100).map(f64::from)
}

/// The Hub shows a tenth at most, and each digit more is sent every five seconds.
fn tenths(number: f64) -> f64 {
    (number * 10.0).round() / 10.0
}

/// The hottest sensor of the best kind there is. Intel Macs read 0 from a sensor they lack.
fn cpu_temperature(readings: &[(String, f64)]) -> Option<f64> {
    let ranked = readings.iter().filter(|(_, degrees)| *degrees > 0.0);
    let ranked = ranked.filter_map(|(name, degrees)| Some((cpu_sensor(name)?, *degrees)));
    let best = ranked.max_by(|(a, hot), (b, hotter)| a.cmp(b).then(hot.total_cmp(hotter)));
    best.map(|(_, degrees)| tenths(degrees))
}

/// How much a sensor says of the CPU: 3 for its die, 2 for its package and 1 for a part of it. AMD has
/// Tdie only where Tctl carries an offset above the real temperature. Apple names its CPU clusters
/// pACC and eACC.
fn cpu_sensor(name: &str) -> Option<u8> {
    let has = |parts: &[&str]| parts.iter().any(|part| name.contains(part));
    if has(&["tdie"]) {
        Some(3)
    } else if has(&["package", "x86_pkg", "tctl"]) {
        Some(2)
    } else if has(&["cpu", "coretemp", "k10temp"])
        || name.starts_with("pacc")
        || name.starts_with("eacc")
    {
        Some(1)
    } else {
        None
    }
}

/// Bytes in and out since the machine started.
type Bytes = (u64, u64);

#[derive(Default)]
struct Counters(Option<(Instant, Bytes)>);

impl Counters {
    /// KiB/s since the last reading, or nothing after a first one or one that went back.
    fn rates(&mut self, now: Instant, bytes: Option<Bytes>) -> (Option<f64>, Option<f64>) {
        let last = std::mem::replace(&mut self.0, bytes.map(|bytes| (now, bytes)));
        let rates = last.zip(bytes).and_then(|((then, before), after)| {
            let seconds = now.saturating_duration_since(then).as_secs_f64();
            let rate = |more: u64| tenths(more as f64 / (1024.0 * seconds));
            let received = after.0.checked_sub(before.0)?;
            let sent = after.1.checked_sub(before.1)?;
            (seconds > 0.0).then(|| (rate(received), rate(sent)))
        });
        rates.unzip()
    }
}

/// The traffic of the machine's own adapters. Loopback, bridges, containers and tunnels carry what
/// never leaves the machine or what one of its adapters counts as well.
#[cfg(target_os = "linux")]
fn network_io() -> Option<Bytes> {
    // sysinfo opens ten files for each interface, and a host of containers has many.
    let interfaces = std::fs::read_to_string("/proc/net/dev").ok()?;
    sum(interfaces.lines().filter_map(|line| {
        let (name, counts) = line.split_once(':')?;
        // sysfs links a device, such as a PCI or USB card, only to an adapter of the machine.
        if !Path::new("/sys/class/net").join(name.trim()).join("device").exists() {
            return None;
        }
        let mut counts = counts.split_whitespace().map(|count| count.parse::<u64>().ok());
        Some((counts.next()??, counts.nth(7)??))
    }))
}

/// As above. macOS names an Ethernet or Wi-Fi port `en` and a number.
#[cfg(target_os = "macos")]
fn network_io() -> Option<Bytes> {
    let networks = sysinfo::Networks::new_with_refreshed_list().ok()?;
    sum(networks
        .iter()
        .filter(|(name, _)| name.as_encoded_bytes().starts_with(b"en"))
        .map(|(_, network)| (network.total_received(), network.total_transmitted())))
}

/// As above. The raw table also lists adapters without an IP address, such as the uplink of a Hyper-V
/// switch, which carries the traffic of the machine while the adapter on top of it is not physical.
#[cfg(windows)]
#[allow(unsafe_code)]
fn network_io() -> Option<Bytes> {
    use windows_sys::Win32::NetworkManagement::IpHelper::{
        FreeMibTable, GetIfTable2Ex, MIB_IF_TABLE2, MibIfTableRaw,
    };
    const FILTER_INTERFACE: u8 = 2;
    const CONNECTOR_PRESENT: u8 = 4;
    let mut table: *mut MIB_IF_TABLE2 = std::ptr::null_mut();
    // SAFETY: table is a place for the pointer this gives.
    if unsafe { GetIfTable2Ex(MibIfTableRaw, &mut table) } != 0 || table.is_null() {
        return None;
    }
    // SAFETY: Windows gave a table with this many rows, which stays until it is freed below.
    let rows = unsafe {
        let first = std::ptr::addr_of!((*table).Table).cast();
        std::slice::from_raw_parts::<windows_sys::Win32::NetworkManagement::IpHelper::MIB_IF_ROW2>(
            first,
            (*table).NumEntries as usize,
        )
    };
    let physical = rows.iter().filter(|row| {
        let flags = row.InterfaceAndOperStatusFlags._bitfield;
        flags & CONNECTOR_PRESENT != 0 && flags & FILTER_INTERFACE == 0
    });
    let bytes = sum(physical.map(|row| (row.InOctets, row.OutOctets)));
    // SAFETY: the table came from GetIfTable2Ex, and nothing reads it after this.
    unsafe { FreeMibTable(table.cast()) };
    bytes
}

fn sum(counts: impl Iterator<Item = Bytes>) -> Option<Bytes> {
    counts.reduce(|(a, b), (more_a, more_b)| (a.saturating_add(more_a), b.saturating_add(more_b)))
}

/// Counts whole disks, since a partition, loop or device-mapper device on one counts the same bytes
/// again.
#[cfg(target_os = "linux")]
fn disk_io() -> Option<Bytes> {
    const SECTOR: u64 = 512;
    let stats = std::fs::read_to_string("/proc/diskstats").ok()?;
    sum(stats.lines().filter_map(|line| {
        let fields: Vec<_> = line.split_whitespace().collect();
        let (name, read, written) = (fields.get(2)?, fields.get(5)?, fields.get(9)?);
        if !Path::new("/sys/block").join(name).join("device").exists() {
            return None;
        }
        Some((read.parse::<u64>().ok()? * SECTOR, written.parse::<u64>().ok()? * SECTOR))
    }))
}

/// Volumes of one Mac disk all show the counters of that disk, so the largest stands for it.
#[cfg(not(target_os = "linux"))]
fn disk_io() -> Option<Bytes> {
    let kind = sysinfo::DiskRefreshKind::nothing().with_io_usage();
    let disks = sysinfo::Disks::new_with_refreshed_list_specifics(kind).ok()?;
    let counts = disks.iter().map(|disk| {
        let usage = disk.usage();
        (usage.total_read_bytes, usage.total_written_bytes)
    });
    if cfg!(target_os = "macos") { counts.max() } else { sum(counts) }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_cpu_temperature_is_the_package_or_the_hottest_cpu_sensor() {
        let of = |readings: &[(&str, f64)]| {
            let readings: Vec<_> =
                readings.iter().map(|(name, degrees)| ((*name).to_owned(), *degrees)).collect();
            cpu_temperature(&readings)
        };
        assert_eq!(of(&[("coretemp core 0", 71.0), ("coretemp package id 0", 68.04)]), Some(68.0));
        assert_eq!(of(&[("k10temp tctl", 85.0), ("k10temp tdie", 58.0)]), Some(58.0));
        assert_eq!(of(&[("cpu a", 40.0), ("cpu b", 45.0), ("nvme composite", 80.0)]), Some(45.0));
        assert_eq!(of(&[("cpu proximity", 0.0), ("nvme composite", 80.0)]), None);
    }

    #[test]
    fn a_rate_needs_two_readings_that_went_forward() {
        let (mut counters, start) = (Counters::default(), Instant::now());
        let after = |seconds| start + Duration::from_secs(seconds);
        assert_eq!(counters.rates(after(0), Some((0, 0))), (None, None));
        assert_eq!(counters.rates(after(2), Some((2048, 4096))), (Some(1.0), Some(2.0)));
        assert_eq!(counters.rates(after(4), Some((0, 9999))), (None, None));
        assert_eq!(counters.rates(after(6), None), (None, None));
        assert_eq!(counters.rates(after(8), Some((1, 1))), (None, None));
    }

    #[test]
    fn a_failed_power_reading_keeps_a_battery_and_forgets_its_charge() {
        let mut sample = Sample::default();
        let mut read = |power| {
            keep_battery(&mut sample, power);
            (sample.battery, sample.power.clone())
        };
        assert_eq!(read(None), (None, None));
        let battery = Power { on_battery: true, percent: Some(80) };
        assert_eq!(read(Some(battery)), (Some(true), Some("Battery \u{b7} 80%".into())));
        assert_eq!(read(None), (Some(true), None));
        let mains = Power { on_battery: false, percent: None };
        assert_eq!(read(Some(mains)), (Some(false), Some("AC".into())));
        assert_eq!(read(None), (None, None));
    }
}
