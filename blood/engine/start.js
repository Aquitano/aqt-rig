// aqt-rig runs this first. It leaves the engine with the language's own globals, writes dates and
// orders strings the way the Go release does, and returns sites() for prelude.js.
(function (untestable) {
  for (const name of [
    "Atomics", "DOMException", "FinalizationRegistry", "InternalError", "SharedArrayBuffer", "WeakRef", "atob", "btoa",
    "performance", "queueMicrotask",
  ]) delete globalThis[name];

  // A frame would hand out the function it stands in, such as the engine's own Date with its clock.
  const { prepareStackTrace: whole } = Error;
  Error.prepareStackTrace = (_, frames) => frames;
  delete Object.getPrototypeOf(new Error().stack[0]).getFunction;
  Error.prepareStackTrace = whole;

  const two = (n) => String(n).padStart(2, "0");
  const day = (d) => `${two(d.getMonth() + 1)}/${two(d.getDate())}/${d.getFullYear()}`;
  const time = (d) => `${two(d.getHours())}:${two(d.getMinutes())}:${two(d.getSeconds())}`;
  const { toString, toTimeString } = Date.prototype;
  const dates = {
    toString: (d) => `${toString.call(d)} (UTC)`,
    toTimeString: (d) => `${toTimeString.call(d)} (UTC)`,
    toLocaleString: (d) => `${day(d)}, ${time(d)}`,
    toLocaleDateString: day,
    toLocaleTimeString: time,
  };
  for (const [name, write] of Object.entries(dates)) {
    const value = { [name]() { return Number.isNaN(this.getTime()) ? "Invalid Date" : write(this); } }[name];
    Object.defineProperty(Date.prototype, name, { value });
  }

  // The helper freezes each value and condition of the machine it makes. `if (env.NAME)` would hold on
  // every machine, so the engine refuses to test one.
  const { freeze, getOwnPropertySymbols } = Object;
  const known = ["aqt-rig.ref", "aqt-rig.condition"];
  Object.defineProperty(Object, "freeze", {
    configurable: true,
    writable: true,
    value: function freezeAndMark(value) {
      if (typeof value === "object" && value !== null) {
        for (const symbol of getOwnPropertySymbols(value)) if (known.includes(symbol.description)) untestable(value);
      }
      return freeze(value);
    },
  });

  // The order of the Unicode collation, which the engine lacks.
  const ORDER = "\t\n\v\f\r _-,;:!?.'\"()[]{}@*/\\&#%`^+<=>|~$0123456789abcdefghijklmnopqrstuvwxyz";
  const place = (letter) => {
    const at = ORDER.indexOf(letter);
    return at < 0 ? ORDER.length + letter.codePointAt(0) : at;
  };
  const compare = (a, b) => {
    for (let i = 0; i < a.length && i < b.length; i++) if (a[i] !== b[i]) return a[i] < b[i] ? -1 : 1;
    return Math.sign(a.length - b.length);
  };
  // Letters decide first, then accents, then case, where the lower one comes first.
  Object.defineProperty(String.prototype, "localeCompare", {
    configurable: true,
    writable: true,
    value: function localeCompare(that) {
      const texts = [String(this), String(that)].map((text) => text.normalize("NFD"));
      const [a, b] = texts.map((text) => {
        const letters = Array.from(text.replace(/\p{M}/gu, ""));
        return {
          letters: letters.map((letter) => place(letter.toLowerCase())),
          accents: Array.from(text.matchAll(/\P{M}(\p{M}*)/gu), (match) => match[1]),
          upper: letters.map((letter) => letter !== letter.toLowerCase()),
        };
      });
      return compare(a.letters, b.letters) || compare(a.accents, b.accents) || compare(a.upper, b.upper);
    },
  });

  // Where the code stands, innermost first. aqt-rig's own scripts and the helper are left out, and
  // so are the functions of the engine and eval, whose names begin with `<` or are none.
  const Err = Error;
  return function sites() {
    const { prepareStackTrace, stackTraceLimit } = Err;
    Err.prepareStackTrace = (_, frames) => frames;
    Err.stackTraceLimit = 1000;
    const frames = new Err().stack;
    Err.prepareStackTrace = prepareStackTrace;
    Err.stackTraceLimit = stackTraceLimit;
    const found = [];
    for (let i = 0; i < frames.length; i++) {
      const file = frames[i].getFileName();
      if (!file || file[0] === "/" || file[0] === "<" || file === ".rig/aqt-rig.ts") continue;
      found[found.length] = `${file}:${frames[i].getLineNumber()}:${frames[i].getColumnNumber()}`;
    }
    return found;
  };
})
