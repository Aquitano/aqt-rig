// aqt-rig runs this before rig.ts, with the function that prints a line to standard error and the
// one that names where rig.ts stands, which the helper reads. The engine has only the language's
// own globals, so what is left to refuse is the clock and chance.
(function (print, sites) {
  function refuse(what, hint = "") {
    return function refused() {
      throw new Error(`aqt-rig: rig.ts must give the same result on every machine and every run, so it cannot ${what}${hint}`);
    };
  }

  // A replaced constructor shares the real one's prototype, and that prototype's constructor points
  // at the replacement, so neither Object.getPrototypeOf nor .constructor leads back to the real one.
  function replaceConstructor(Real, Replacement) {
    Replacement.prototype = Real.prototype;
    Object.defineProperty(Real.prototype, "constructor", { value: Replacement, writable: true, configurable: true });
    return Replacement;
  }
  const RealDate = Date;
  globalThis.Date = replaceConstructor(RealDate, function Date(...args) {
    if (!new.target) refuse("read the clock (Date())")();
    if (args.length === 0) refuse("read the clock (new Date())", "; write the date as a literal")();
    return Reflect.construct(RealDate, args, new.target);
  });
  Date.now = refuse("read the clock (Date.now())");
  Date.parse = RealDate.parse;
  Date.UTC = RealDate.UTC;
  Math.random = refuse("use Math.random()");

  // The engine's toLocaleString of a number is its toString, which would read a locale as a radix.
  for (const proto of [Number.prototype, BigInt.prototype]) {
    const toString = proto.toString;
    proto.toLocaleString = function toLocaleString() {
      return toString.call(this);
    };
  }

  delete globalThis.GoError;
  Object.defineProperty(globalThis, Symbol.for("aqt-rig.sites"), { value: sites, configurable: true });

  const say = (...args) => print(args.map(String).join(" "));
  globalThis.console = Object.freeze({ log: say, info: say, debug: say, warn: say, error: say });
});
