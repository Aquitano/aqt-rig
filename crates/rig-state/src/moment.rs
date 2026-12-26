use std::fmt::{self, Display, Formatter};
use std::time::{Duration, SystemTime};

use jiff::Timestamp;
use jiff::fmt::temporal::Pieces;
use jiff::tz::{Offset, TimeZone};
use serde::{Deserialize, Deserializer, Serialize, Serializer, de};

/// A point in time with the offset of the clock that read it. Its text is the RFC 3339 text Go
/// writes: as many digits of a second as it has, and `Z` for no offset.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct Moment {
    at: Timestamp,
    offset: Offset,
}

/// The zone of this machine, read as Go does. Only its offset counts here, and the library would list
/// every zone there is to find the name.
fn system_zone() -> TimeZone {
    let is_set = std::env::var_os("TZ").is_some();
    let data = (cfg!(unix) && !is_set).then(|| std::fs::read("/etc/localtime").ok()).flatten();
    let zone = data.and_then(|data| TimeZone::tzif("", &data).ok());
    zone.unwrap_or_else(TimeZone::system)
}

/// Seconds from 1970 to the start of the year 1, which Go writes for no time.
const NEVER: i64 = -62_135_596_800;

impl Default for Moment {
    fn default() -> Self {
        Self { at: Timestamp::from_second(NEVER).unwrap_or(Timestamp::MIN), offset: Offset::UTC }
    }
}

impl Moment {
    /// The time a clock gave, in the time zone of this machine. A clock outside the years a date can
    /// have gives the default, which is no time.
    pub fn new(at: SystemTime) -> Self {
        Self::in_zone(at, &system_zone())
    }

    pub fn in_zone(at: SystemTime, zone: &TimeZone) -> Self {
        Timestamp::try_from(at)
            .map_or_else(|_| Self::default(), |at| Self { at, offset: zone.to_offset(at) })
    }

    /// Whether this is the time Go writes for none.
    pub fn is_never(self) -> bool {
        self.at.as_second() == NEVER
    }

    pub fn time(self) -> SystemTime {
        SystemTime::try_from(self.at).unwrap_or(SystemTime::UNIX_EPOCH)
    }

    /// How long after `earlier` this is, or zero when it is before it.
    pub fn since(self, earlier: Self) -> Duration {
        self.at.duration_since(earlier.at).try_into().unwrap_or_default()
    }

    fn whole_second(self) -> Timestamp {
        Timestamp::from_second(self.at.as_second()).unwrap_or(self.at)
    }

    pub(crate) fn utc_second(self) -> jiff::civil::DateTime {
        TimeZone::UTC.to_datetime(self.whole_second())
    }

    pub fn in_utc(self) -> Self {
        Self { offset: Offset::UTC, ..self }
    }

    /// The text without the parts of a second.
    pub fn to_the_second(self) -> String {
        Self { at: self.whole_second(), ..self }.to_string()
    }
}

impl Display for Moment {
    fn fmt(&self, f: &mut Formatter<'_>) -> fmt::Result {
        if self.offset.seconds() / 60 == 0 {
            self.at.fmt(f)
        } else {
            self.at.display_with_offset(self.offset).fmt(f)
        }
    }
}

impl Serialize for Moment {
    fn serialize<S: Serializer>(&self, to: S) -> Result<S::Ok, S::Error> {
        to.collect_str(self)
    }
}

impl<'de> Deserialize<'de> for Moment {
    fn deserialize<D: Deserializer<'de>>(from: D) -> Result<Self, D::Error> {
        let text = String::deserialize(from)?;
        let at = text.parse().map_err(de::Error::custom)?;
        let pieces = Pieces::parse(&text).map_err(de::Error::custom)?;
        Ok(Self { at, offset: pieces.to_numeric_offset().unwrap_or(Offset::UTC) })
    }
}

/// Reads a time that may be missing, which an earlier release could also write as the year 1.
pub(crate) fn optional<'de, D: Deserializer<'de>>(from: D) -> Result<Option<Moment>, D::Error> {
    Ok(Option::<Moment>::deserialize(from)?.filter(|at| !at.is_never()))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_zone_of_the_machine_has_the_offsets_that_its_name_stands_for() {
        let day = Duration::from_hours(24);
        for days in (0..40 * 365).step_by(30) {
            let at = SystemTime::UNIX_EPOCH + day * days;
            assert_eq!(Moment::new(at), Moment::in_zone(at, &TimeZone::system()), "day {days}");
        }
    }
}
