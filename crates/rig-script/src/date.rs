//! Dates as text. The engine's own parser reads a time without a zone in the machine's zone and takes
//! forms Go's engine does not, so this follows Go's, with UTC as the only zone.

/// A date a `Date` can hold, in milliseconds since 1970 UTC.
pub fn parse(text: &str) -> Option<f64> {
    const LATEST: i64 = 8_640_000_000_000_000;
    let date = Reader(text).iso().or_else(|| Reader(text).other())?;
    let midnight = date.hour == 24 && (date.minute, date.second, date.millisecond) == (0, 0, 0);
    if !(-271_821..=275_760).contains(&date.year)
        || date.month > 12
        || date.day > 31
        || date.hour > 23 && !midnight
        || date.minute > 59
        || date.second > 59
    {
        return None;
    }
    let minutes = date.hour * 60 + date.minute - date.offset;
    let seconds = days(date.year, date.month, date.day) * 86_400 + minutes * 60 + date.second;
    let milliseconds = seconds * 1000 + date.millisecond;
    (milliseconds.abs() <= LATEST).then_some(milliseconds as f64)
}

fn days(year: i64, month: i64, day: i64) -> i64 {
    let year = if month > 2 { year } else { year - 1 };
    let era = year.div_euclid(400);
    let year_of_era = year.rem_euclid(400);
    let day_of_year = (153 * ((month + 9) % 12) + 2) / 5 + day - 1;
    era * 146_097 + year_of_era * 365 + year_of_era / 4 - year_of_era / 100 + day_of_year - 719_468
}

struct Date {
    year: i64,
    month: i64,
    day: i64,
    hour: i64,
    minute: i64,
    second: i64,
    millisecond: i64,
    /// Minutes east of UTC.
    offset: i64,
}

impl Date {
    fn first_of(year: i64) -> Self {
        Self { year, month: 1, day: 1, hour: 0, minute: 0, second: 0, millisecond: 0, offset: 0 }
    }
}

/// The text that is left.
struct Reader<'a>(&'a str);

impl Reader<'_> {
    fn next(&self) -> Option<u8> {
        self.0.bytes().next()
    }

    fn skip(&mut self, char: char) -> bool {
        self.0.strip_prefix(char).map(|rest| self.0 = rest).is_some()
    }

    fn skip_until(&mut self, stops: &str) {
        self.0 = self.0.trim_start_matches(|char| !stops.contains(char));
    }

    fn word(&mut self, word: &str) -> bool {
        let found = self.0.get(..word.len()).is_some_and(|start| start.eq_ignore_ascii_case(word));
        if found {
            self.0 = &self.0[word.len()..];
        }
        found
    }

    fn digits(&mut self, least: usize, most: usize) -> Option<i64> {
        let count = self.0.bytes().take(most).take_while(u8::is_ascii_digit).count();
        if count < least {
            return None;
        }
        let (digits, rest) = self.0.split_at(count);
        self.0 = rest;
        digits.parse().ok()
    }

    fn milliseconds(&mut self) -> i64 {
        let Some(rest) = self.0.strip_prefix(['.', ',']) else { return 0 };
        let count = rest.bytes().take(9).take_while(u8::is_ascii_digit).count();
        if count == 0 {
            return 0;
        }
        let digits = rest[..count].bytes().map(|digit| i64::from(digit - b'0'));
        self.0 = &rest[count..];
        digits.zip([100, 10, 1]).map(|(digit, unit)| digit * unit).sum()
    }

    fn offset(&mut self, strict: bool) -> Option<i64> {
        let sign = match self.next()? {
            b'Z' => {
                self.0 = &self.0[1..];
                return Some(0);
            }
            b'+' => 1,
            b'-' => -1,
            _ => return None,
        };
        let mut rest = Reader(&self.0[1..]);
        let before = rest.0.len();
        let mut hours = rest.digits(1, 9)?;
        let mut count = before - rest.0.len();
        let mut minutes = 0;
        if strict && count != 2 && count != 4 {
            return None;
        }
        while count > 4 {
            count -= 2;
            hours /= 100;
        }
        if count > 2 {
            minutes = hours % 100;
            hours /= 100;
        } else if rest.skip(':') {
            minutes = rest.digits(2, 2)?;
        }
        if hours > 23 || minutes > 59 {
            return None;
        }
        self.0 = rest.0;
        Some(sign * (hours * 60 + minutes))
    }

    fn iso(mut self) -> Option<Date> {
        let year = match self.next()? {
            sign @ (b'+' | b'-') => {
                self.0 = &self.0[1..];
                let year = self.digits(6, 6)?;
                if sign == b'-' && year == 0 {
                    return None;
                }
                if sign == b'-' { -year } else { year }
            }
            _ => self.digits(4, 4)?,
        };
        let mut date = Date::first_of(year);
        if self.skip('-') {
            date.month = self.digits(2, 2).filter(|&month| month > 0)?;
            if self.skip('-') {
                date.day = self.digits(2, 2).filter(|&day| day > 0)?;
            }
        }
        if self.skip('T') {
            date.hour = self.digits(2, 2)?;
            if !self.skip(':') {
                return None;
            }
            date.minute = self.digits(2, 2)?;
            if self.skip(':') {
                date.second = self.digits(2, 2)?;
                date.millisecond = self.milliseconds();
            }
        }
        if !self.0.is_empty() {
            date.offset = self.offset(true)?;
        }
        self.0.is_empty().then_some(date)
    }

    fn other(mut self) -> Option<Date> {
        const MONTHS: [&str; 12] =
            ["jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"];
        let century = |year: i64| {
            year + if year < 50 {
                2000
            } else if year < 100 {
                1900
            } else {
                0
            }
        };
        let mut date = Date::first_of(2001);
        let mut numbers: Vec<i64> = Vec::new();
        let (mut has_year, mut has_month, mut has_time) = (false, false, false);
        loop {
            self.0 = self.0.trim_start_matches(' ');
            let Some(first) = self.next() else { break };
            if matches!(first, b'+' | b'-') {
                let offset = if has_time { self.offset(false) } else { None };
                if let Some(offset) = offset {
                    date.offset = offset;
                } else {
                    self.0 = &self.0[1..];
                    if let Some(year) = self.digits(1, 9) {
                        if first == b'-' && year == 0 {
                            return None;
                        }
                        date.year = if first == b'-' { -year } else { year };
                        has_year = true;
                    }
                }
            } else if first.is_ascii_digit() {
                let before = self.0.len();
                let number = self.digits(1, 9)?;
                let count = before - self.0.len();
                if self.skip(':') {
                    date.hour = number;
                    date.minute = self.digits(1, 2)?;
                    if self.skip(':') {
                        date.second = self.digits(1, 2)?;
                        date.millisecond = self.milliseconds();
                    }
                    has_time = true;
                    let mut rest = Reader(self.0.trim_start_matches(' '));
                    if rest.word("pm") {
                        date.hour += if date.hour < 12 { 12 } else { 0 };
                        self.0 = rest.0;
                        continue;
                    }
                    if rest.word("am") {
                        date.hour = if date.hour == 12 { 0 } else { date.hour };
                        self.0 = rest.0;
                        continue;
                    }
                } else if count > 2 {
                    date.year = number;
                    has_year = true;
                } else if !(1..=31).contains(&number) {
                    date.year = century(number);
                    has_year = true;
                } else if numbers.len() == 3 {
                    return None;
                } else {
                    numbers.push(number);
                }
            } else if let Some(month) = MONTHS.iter().position(|month| self.word(month)) {
                date.month = month as i64 + 1;
                has_month = true;
                self.skip_until("0123456789 -/(");
            } else if let Some(offset) = self.zone() {
                date.offset = offset;
                if self.next().is_some_and(|next| next.is_ascii_alphabetic()) {
                    return None;
                }
                continue;
            } else if first == b'(' {
                let mut level = 0;
                let end = self.0.find(|char| {
                    level += i32::from(char == '(') - i32::from(char == ')');
                    level == 0
                })?;
                self.0 = &self.0[end + 1..];
            } else if first == b')' || has_year || has_month || has_time || !numbers.is_empty() {
                return None;
            } else {
                self.skip_until(" -/(");
            }
            self.0 = self.0.trim_start_matches(['-', '/', '.', ',']);
        }
        if numbers.len() + usize::from(has_year) + usize::from(has_month) > 3 {
            return None;
        }
        match (numbers.as_slice(), has_year, has_month) {
            ([], true, _) => {}
            (&[day], _, true) => date.day = day,
            (&[month], _, false) => date.month = month,
            (&[day, year], false, true) => (date.day, date.year) = (day, century(year)),
            (&[month, day], _, _) => (date.month, date.day) = (month, day),
            (&[month, day, year], _, _) => {
                (date.month, date.day, date.year) = (month, day, century(year))
            }
            _ => return None,
        }
        (date.month > 0 && date.day > 0).then_some(date)
    }

    fn zone(&mut self) -> Option<i64> {
        const ZONES: [(&str, i64); 18] = [
            ("gmt", 0),
            ("utc", 0),
            ("ut", 0),
            ("z", 0),
            ("edt", -4),
            ("est", -5),
            ("cdt", -5),
            ("cst", -6),
            ("mdt", -6),
            ("mst", -7),
            ("pdt", -7),
            ("pst", -8),
            ("wet", 0),
            ("west", 1),
            ("cet", 1),
            ("cest", 2),
            ("eet", 2),
            ("eest", 3),
        ];
        ZONES.iter().find(|(name, _)| self.word(name)).map(|(_, hours)| hours * 60)
    }
}
