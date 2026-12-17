const version = "8.1.28";
const base = `https://github.com/router-for-me/CLIProxyAPI/releases/download/v${version}/CLIProxyAPI_${version}_linux`;

/** One archive of a CLIProxyAPI release per architecture, with the digests of its checksums.txt. */
export const release = {
  version,
  amd64: {
    url: `${base}_amd64.tar.gz`,
    sha256: "529cb737cb470f11e038ce58492cd8ec3ab6888b6e9724622e4e5c4797a6f060",
  },
  arm64: {
    url: `${base}_aarch64.tar.gz`,
    sha256: "cf528fe9d92a28deb75d30151b0770d774251c33562bf690e53cf47d09992639",
  },
} as const;
