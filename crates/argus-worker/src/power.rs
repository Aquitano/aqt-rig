//! Whether the machine runs on its battery.

use std::time::Duration;

use rig_system::Programs;

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Power {
    pub on_battery: bool,
    pub percent: Option<u8>,
}

impl Power {
    pub fn label(&self) -> String {
        let source = if self.on_battery { "Battery" } else { "AC" };
        match self.percent {
            Some(percent) => format!("{source} \u{b7} {percent}%"),
            None => source.into(),
        }
    }
}

#[cfg(target_os = "linux")]
pub fn read(_: &dyn Programs, _: Duration) -> Option<Power> {
    linux::read(std::path::Path::new("/sys/class/power_supply"))
}

#[cfg(target_os = "macos")]
pub fn read(programs: &dyn Programs, limit: Duration) -> Option<Power> {
    let call = rig_system::Call::new("pmset", ["-g", "batt"]).within(Some(limit));
    from_pmset(&String::from_utf8_lossy(&programs.run(&call).ok()?))
}

#[cfg(windows)]
pub fn read(_: &dyn Programs, _: Duration) -> Option<Power> {
    windows::read()
}

#[cfg(any(target_os = "macos", test))]
fn from_pmset(said: &str) -> Option<Power> {
    let before = said.split('%').next().filter(|before| before.len() < said.len())?;
    let digits = before.len() - before.trim_end_matches(|c: char| c.is_ascii_digit()).len();
    let percent = before[before.len() - digits..].parse::<u8>().ok()?;
    let on_battery = said.contains("Battery Power");
    (on_battery || said.contains("AC Power"))
        .then(|| Power { on_battery, percent: Some(percent).filter(|percent| *percent <= 100) })
}

#[cfg(target_os = "linux")]
mod linux {
    use std::fs;
    use std::path::Path;

    use super::Power;

    /// Says that the machine is on AC only when nothing it could not read may be a battery in use.
    pub fn read(supplies: &Path) -> Option<Power> {
        let (mut idle, mut is_unsure, mut has_adapter) = (None, false, false);
        for entry in fs::read_dir(supplies).ok()? {
            let folder = entry.ok()?.path();
            let read = |key: &str| {
                let text = fs::read_to_string(folder.join(key)).unwrap_or_default();
                text.trim().to_owned()
            };
            let scope = read("scope");
            if scope == "Device" || read("present") == "0" {
                continue;
            }
            let kind = read("type");
            if kind != "Battery" {
                is_unsure |= kind.is_empty();
                let name = folder.file_name().unwrap_or_default().to_string_lossy();
                has_adapter |= is_adapter_online(&name, &kind, &scope, read);
                continue;
            }
            let percent = read("capacity").parse::<u8>().ok().filter(|percent| *percent <= 100);
            match read("status").as_str() {
                "Discharging" => return Some(Power { on_battery: true, percent }),
                "Charging" | "Full" | "Not charging" => idle = Some(percent),
                _ => is_unsure = true,
            }
        }
        match idle {
            Some(percent) if !is_unsure => Some(Power { on_battery: false, percent }),
            Some(_) | None => has_adapter.then_some(Power { on_battery: false, percent: None }),
        }
    }

    fn is_adapter_online(
        name: &str,
        kind: &str,
        scope: &str,
        read: impl Fn(&str) -> String,
    ) -> bool {
        // Linux says 1 for a fixed voltage and 2 for a programmable one.
        if !matches!(read("online").as_str(), "1" | "2") {
            return false;
        }
        if kind == "Mains" || scope == "System" && kind.starts_with("USB") {
            return true;
        }
        // ChromeOS EC leaves out the scope and calls even an unused input online.
        kind == "USB"
            && scope.is_empty()
            && name.starts_with("CROS_USBPD_CHARGER")
            && read("status") == "Charging"
    }
}

#[cfg(windows)]
mod windows {
    use windows_sys::Win32::System::Power::{GetSystemPowerStatus, SYSTEM_POWER_STATUS};

    use super::Power;

    #[allow(unsafe_code)]
    pub fn read() -> Option<Power> {
        const UNKNOWN: u8 = 255;
        const NO_BATTERY: u8 = 128;
        let mut status = SYSTEM_POWER_STATUS::default();
        // SAFETY: status is of the kind this writes.
        let is_read = unsafe { GetSystemPowerStatus(&mut status) } != 0;
        if !is_read || status.ACLineStatus > 1 || status.BatteryFlag == UNKNOWN {
            return None;
        }
        Some(Power {
            on_battery: status.ACLineStatus == 0 && status.BatteryFlag & NO_BATTERY == 0,
            percent: Some(status.BatteryLifePercent).filter(|percent| *percent <= 100),
        })
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn pmset_names_the_source_and_the_charge() {
        let of = |source: &str, charge: &str| {
            from_pmset(&format!(
                "Now drawing from '{source}'\n -InternalBattery-0 (id=1)\t{charge}"
            ))
        };
        let at = |on_battery, percent| Some(Power { on_battery, percent: Some(percent) });
        assert_eq!(of("Battery Power", "91%; discharging"), at(true, 91));
        assert_eq!(of("AC Power", "100%; charged"), at(false, 100));
        assert_eq!(of("AC Power", "no charge"), None);
        assert_eq!(of("UPS", "50%"), None);
    }

    #[cfg(target_os = "linux")]
    #[test]
    fn a_battery_in_use_or_one_that_cannot_be_read_is_never_ac() {
        let read = |supplies: &[(&str, &[(&str, &str)])]| {
            let folder = tempfile::tempdir().unwrap();
            for (name, keys) in supplies {
                std::fs::create_dir(folder.path().join(name)).unwrap();
                for (key, value) in *keys {
                    let path = folder.path().join(name).join(key);
                    std::fs::write(path, format!("{value}\n")).unwrap();
                }
            }
            linux::read(folder.path())
        };
        let battery =
            |status: &'static str| [("type", "Battery"), ("status", status), ("capacity", "77")];
        let mains = [("type", "Mains"), ("online", "1")];
        let ac = |percent| Some(Power { on_battery: false, percent });
        let in_use = Some(Power { on_battery: true, percent: Some(77) });
        assert_eq!(read(&[]), None);
        assert_eq!(read(&[("AC", &mains), ("BAT0", &battery("Discharging"))]), in_use);
        assert_eq!(read(&[("BAT0", &battery("Full")), ("BAT1", &battery("Discharging"))]), in_use);
        assert_eq!(read(&[("BAT0", &battery("Full"))]), ac(Some(77)));
        assert_eq!(read(&[("BAT0", &battery("Full")), ("BAT1", &battery("Unknown"))]), None);
        assert_eq!(read(&[("AC", &mains), ("BAT1", &battery("Unknown"))]), ac(None));
        assert_eq!(read(&[("AC", &[("type", "Mains"), ("online", "0")])]), None);
        assert_eq!(read(&[("mouse", &[("type", "Battery"), ("scope", "Device")])]), None);
    }
}
