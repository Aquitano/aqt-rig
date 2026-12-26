import { runners } from "./release-targets.ts";

if (runners.length !== 6 || new Set(runners.map(r => r.target)).size !== 6) throw Error("missing release target");
for (const os of ["linux", "darwin", "windows"]) {
  for (const arch of ["amd64", "arm64"]) {
    if (!runners.some(r => r.platform === `${os}_${arch}`)) throw Error(`missing ${os} ${arch}`);
  }
}
console.log(JSON.stringify({ include: runners }));
