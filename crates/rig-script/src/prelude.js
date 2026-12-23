// Runs before internal/rigts/prelude.js, which both engines share. It takes away what QuickJS has and
// the other engine has not, and every way QuickJS has to the clock and to the machine's time zone and
// locale. It captures what it calls later, so that rig.ts cannot put its own function in between.
(function (host) {
  const { apply, construct, defineProperty, getOwnPropertyDescriptor, ownKeys } = Reflect;
  const RealError = Error, RealDate = Date, RealString = String, RealTypeError = TypeError;
  const { UTC } = RealDate;

  const allowed = new Set([
    "AggregateError", "Array", "ArrayBuffer", "BigInt", "BigInt64Array", "BigUint64Array", "Boolean", "DataView", "Date", "Error",
    "EvalError", "Float16Array", "Float32Array", "Float64Array", "Function", "Infinity", "Int16Array", "Int32Array", "Int8Array",
    "Iterator", "JSON", "Map", "Math", "NaN", "Number", "Object", "Promise", "Proxy", "RangeError", "ReferenceError", "Reflect",
    "RegExp", "Set", "String", "Symbol", "SyntaxError", "TypeError", "URIError", "Uint16Array", "Uint32Array", "Uint8Array",
    "Uint8ClampedArray", "WeakMap", "WeakSet", "decodeURI", "decodeURIComponent", "encodeURI", "encodeURIComponent", "escape", "eval",
    "globalThis", "isFinite", "isNaN", "parseFloat", "parseInt", "undefined", "unescape", Symbol.toStringTag,
  ]);
  for (const name of ownKeys(globalThis)) if (!allowed.has(name)) delete globalThis[name];

  // 64 is the most QuickJS gives.
  // A call site leads to the function that is running, so to the real Date while it reads an argument.
  Error.stackTraceLimit = 64;
  for (const name of ["prepareStackTrace", "captureStackTrace", "stackTraceLimit"]) delete Error[name];
  const stack = getOwnPropertyDescriptor(Error.prototype, "stack");
  const stackOf = (error) => apply(stack.get, error, []);
  defineProperty(Error.prototype, "stack", {
    ...stack,
    get() {
      const raw = stackOf(this);
      return typeof raw === "string" ? host.readable(raw) : raw;
    },
  });

  function primitive(value) {
    if (value === null || typeof value !== "object" && typeof value !== "function") return value;
    const convert = value[Symbol.toPrimitive];
    if (convert !== undefined && convert !== null) {
      const result = apply(convert, value, ["default"]);
      if (result === null || typeof result !== "object" && typeof result !== "function") return result;
    } else {
      for (const name of ["valueOf", "toString"]) {
        const method = value[name];
        if (typeof method !== "function") continue;
        const result = apply(method, value, []);
        if (result === null || typeof result !== "object" && typeof result !== "function") return result;
      }
    }
    throw new RealTypeError("Cannot convert object to primitive value");
  }
  const { getTime } = RealDate.prototype;
  function timeOf(args) {
    if (args.length > 1) return apply(UTC, undefined, args);
    let value = args[0];
    try {
      return apply(getTime, value, []);
    } catch {
      value = primitive(value);
    }
    return typeof value === "string" ? host.parseDate(value) : value;
  }
  // The shared prelude refuses both calls that read the clock before they get here.
  function OwnDate(...args) {
    if (!new.target || args.length === 0) throw new RealTypeError("Date needs a date");
    return construct(RealDate, [timeOf(args)], new.target);
  }
  OwnDate.prototype = RealDate.prototype;
  OwnDate.UTC = UTC;
  OwnDate.parse = function parse(text) {
    return host.parseDate(RealString(text));
  };
  globalThis.Date = OwnDate;

  const date = RealDate.prototype;
  const method = (name, value) => defineProperty(date, name, { value, writable: true, configurable: true });
  for (const part of ["FullYear", "Month", "Date", "Day", "Hours", "Minutes", "Seconds", "Milliseconds"]) {
    method(`get${part}`, date[`getUTC${part}`]);
    if (part !== "Day") method(`set${part}`, date[`setUTC${part}`]);
  }
  const { getUTCFullYear, getUTCMonth, getUTCDate, getUTCDay, getUTCHours, getUTCMinutes, getUTCSeconds, setUTCFullYear } = date;
  method("getTimezoneOffset", function getTimezoneOffset() {
    return apply(getTime, this, []) * 0 + 0;
  });
  method("getYear", function getYear() {
    return apply(getUTCFullYear, this, []) - 1900;
  });
  method("setYear", function setYear(year) {
    const whole = Math.trunc(year);
    return apply(setUTCFullYear, this, [whole >= 0 && whole <= 99 ? 1900 + whole : whole]);
  });
  const digits = (number, width = 2) => (number < 0 ? "-" : "") + RealString(Math.abs(number)).padStart(width, "0");
  const days = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
  const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];
  const written = (name, format) => method(name, { [name]() {
    if (Number.isNaN(apply(getTime, this, []))) return "Invalid Date";
    const get = (getter) => apply(getter, this, []);
    const month = get(getUTCMonth), day = digits(get(getUTCDate)), year = digits(get(getUTCFullYear), 4);
    const time = [getUTCHours, getUTCMinutes, getUTCSeconds].map((getter) => digits(get(getter))).join(":");
    return format(`${days[get(getUTCDay)]} ${months[month]} ${day} ${year}`, time, `${digits(month + 1)}/${day}/${year}`);
  } }[name]);
  written("toString", (date, time) => `${date} ${time} GMT+0000 (UTC)`);
  written("toDateString", (date) => date);
  written("toTimeString", (_, time) => `${time} GMT+0000 (UTC)`);
  written("toLocaleString", (_, time, numbers) => `${numbers}, ${time}`);
  written("toLocaleDateString", (_, _time, numbers) => numbers);
  written("toLocaleTimeString", (_, time) => time);

  defineProperty(String.prototype, "localeCompare", { value: function localeCompare(other) {
    if (this === undefined || this === null) throw new RealTypeError("localeCompare needs a string");
    return host.compare(RealString(this), RealString(other));
  }, writable: true, configurable: true });

  return { stackOf, sites: () => host.sites(stackOf(new RealError())) };
});
