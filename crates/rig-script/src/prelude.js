// Runs before rig.ts. It removes QuickJS globals the host does not expose and
// every way the script can reach the clock or the machine's time zone and
// locale. It captures what it calls later, so that rig.ts cannot put its own function in between.
(function (host, print) {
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
  function refuse(what, hint = "") {
    return function refused() {
      throw new RealError(`aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ${what}${hint}`);
    };
  }
  const OwnDate = function Date(...args) {
    if (!new.target) refuse("read the clock (Date())")();
    if (args.length === 0) refuse("read the clock (new Date())", "; write the date as a literal")();
    return construct(RealDate, [timeOf(args)], new.target);
  };
  OwnDate.prototype = RealDate.prototype;
  OwnDate.now = refuse("read the clock (Date.now())");
  OwnDate.UTC = UTC;
  OwnDate.parse = function parse(text) {
    return host.parseDate(RealString(text));
  };
  globalThis.Date = OwnDate;
  Math.random = refuse("use Math.random()");

  const date = RealDate.prototype;
  const method = (name, value) => defineProperty(date, name, { value, writable: true, configurable: true });
  // So that .constructor does not lead back to the real one.
  method("constructor", OwnDate);
  for (const part of ["FullYear", "Month", "Date", "Day", "Hours", "Minutes", "Seconds", "Milliseconds"]) {
    method(`get${part}`, date[`getUTC${part}`]);
    if (part !== "Day") method(`set${part}`, date[`setUTC${part}`]);
  }
  const { getUTCFullYear, getUTCMonth, setUTCFullYear, toUTCString } = date;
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
  const written = (name, format) => method(name, { [name]() {
    const text = apply(toUTCString, this, []);
    if (text === "Invalid Date") return text;
    const [weekday, day, month, year, time] = text.replace(",", "").split(" ");
    const number = RealString(apply(getUTCMonth, this, []) + 1).padStart(2, "0");
    return format(`${weekday} ${month} ${day} ${year}`, time, `${number}/${day}/${year}`);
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

  // Names where rig.ts stands, which the helper reads.
  defineProperty(globalThis, Symbol.for("aqt-rig.sites"), { value: () => host.sites(stackOf(new RealError())), configurable: true });

  const say = (...args) => print(args.map(String).join(" "));
  globalThis.console = Object.freeze({ log: say, info: say, debug: say, warn: say, error: say });

  return stackOf;
});
