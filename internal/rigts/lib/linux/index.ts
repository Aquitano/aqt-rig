import { auto, hold, shell, type SystemModule, type System } from "aqt-rig";

/** An amount of memory or disk, such as 6G or 512M. */
export type Size = `${number}G` | `${number}M`;

/** The size in MiB. */
export function mib(size: Size): number {
  const n = Number(size.slice(0, -1)) * (size.endsWith("G") ? 1024 : 1);
  if (!Number.isInteger(n) || n < 1) throw new Error(`expected a size such as 6G or 512M, got ${size}`);
  return n;
}

/** Packages of the distribution, { name: version } at exactly that version. Call it as often as you like: a machine gets them all. */
export const apt = (...names: Parameters<System["apt"]>): SystemModule => auto("apt", (s) => s.apt(...names));

/** The account of the machine's user. Its services start at boot. A group or shell that goes from here stays on the account. */
export const account = (o: { shell?: `/${string}`; uid?: number; groups?: readonly string[] } = {}): SystemModule => auto("account", (s) => {
  const { shell: login = "/bin/bash", uid, groups = [] } = o;
  s.step("create the account", {
    check: shell`getent passwd ${s.user}`,
    run: shell`useradd --create-home --home-dir ${s.home} --shell ${login} ${uid === undefined ? "" : `--uid ${uid}`} ${s.user}`,
  });
  s.step("set the login shell", {
    check: shell`[ "$(getent passwd ${s.user} | cut -d: -f7)" = ${login} ]`,
    run: shell`test -x ${login} && usermod --shell ${login} ${s.user}`,
  });
  for (const group of groups) addToGroup(s, group);
  s.step("start its services at boot", {
    check: shell`[ -e /var/lib/systemd/linger/${s.user} ] && systemctl is-active -q "user@$(id -u ${s.user}).service"`,
    run: shell`loginctl enable-linger ${s.user} && systemctl start "user@$(id -u ${s.user}).service"`,
  });
});

function addToGroup(s: System, group: string) {
  s.step(`add the user to ${group}`, {
    check: shell`id -nG ${s.user} | tr ' ' '\n' | grep -qx ${group}`,
    run: shell`getent group ${group} >/dev/null || groupadd --system ${group}
usermod --append --groups ${group} ${s.user}`,
  });
}

/** The user may run everything as root without a password. */
export const passwordlessSudo: SystemModule = hold("passwordless-sudo", (s) => {
  s.file(`/etc/sudoers.d/90-${s.user}-nopasswd`, {
    text: `${s.user} ALL=(ALL:ALL) NOPASSWD: ALL\n`,
    mode: "440",
    check: "visudo -cqf %s",
  });
});

/** SSH logins take a key and no password. */
export const ssh: SystemModule = hold("ssh", (s) => {
  s.apt("openssh-server");
  s.step("find a key that can log in", {
    check: shell`for keys in /root/.ssh/authorized_keys /home/*/.ssh/authorized_keys; do
  if ssh-keygen -l -f "$keys" >/dev/null 2>&1; then exit 0; fi
done
exit 1`,
    run: shell`echo "no account has a valid key in authorized_keys, so nobody could log in without a password" >&2; exit 1`,
  });
  // The first value sshd reads wins, and cloud images bring a 50-cloud-init.conf.
  s.file("/etc/ssh/sshd_config.d/10-key-only.conf", {
    text: "PasswordAuthentication no\nKbdInteractiveAuthentication no\nPermitRootLogin prohibit-password\n",
    check: "mkdir -p /run/sshd && /usr/sbin/sshd -t -f %s",
    then: "mkdir -p /run/sshd && /usr/sbin/sshd -t && systemctl try-reload-or-restart ssh.service",
  });
});

/** Closes every port but those in `allow`, such as 22/tcp. Everything may come in over an interface in `trust`, such as tailscale0. */
export const firewall = (o: { allow?: readonly string[]; trust?: readonly string[] }): SystemModule => hold("firewall", (s) => {
  const { allow = [], trust = [] } = o;
  const isSsh = (port: string) => /^(22(\/tcp)?|ssh|OpenSSH)$/.test(port);
  if (!allow.some(isSsh) && trust.length === 0) {
    throw new Error("firewall() would close SSH: allow 22/tcp, or trust the interface you log in over");
  }
  s.apt("ufw");
  for (const rule of [...allow.map((port) => `allow ${port}`), ...trust.map((name) => `allow in on ${name}`)]) {
    s.step(rule, {
      check: shell`ufw show added | grep -qxF "ufw ${rule}"`,
      run: shell`ufw ${rule}`,
      // The firewall may have been on before, so the rule for SSH stays.
      ...(isSsh(rule.slice("allow ".length)) ? {} : { undo: shell`ufw delete ${rule}` }),
    });
  }
  s.step("refuse everything else", {
    check: shell`grep -qx 'DEFAULT_INPUT_POLICY="DROP"' /etc/default/ufw`,
    run: shell`ufw default deny incoming`,
  });
  s.step("turn the firewall on", {
    check: shell`ufw status | grep -qx "Status: active"`,
    run: shell`ufw --force enable`,
    undo: shell`ufw disable`,
  });
});

/** Installs security updates every day. */
export const securityUpdates: SystemModule = auto("security-updates", (s) => {
  s.apt("unattended-upgrades");
  s.file("/etc/apt/apt.conf.d/20auto-upgrades", {
    text: 'APT::Periodic::Update-Package-Lists "1";\nAPT::Periodic::Unattended-Upgrade "1";\n',
  });
});

/** A swap file at /swapfile. One that is there keeps its size. */
export const swap = (size: Size): SystemModule => auto("swap", (s) => {
  s.step("create /swapfile", {
    check: shell`[ "$(blkid -p -s TYPE -o value /swapfile)" = swap ]`,
    run: shell`if [ -e /swapfile ] && [ -s /swapfile ]; then echo "/swapfile is there and is no swap file" >&2; exit 1; fi
rm -f /swapfile.new
fallocate -l ${mib(size)}M /swapfile.new
chmod 600 /swapfile.new
mkswap /swapfile.new
mv /swapfile.new /swapfile`,
  });
  s.step("use /swapfile from boot on", {
    check: shell`grep -q '^/swapfile[[:space:]]' /etc/fstab`,
    run: shell`sed -i -e '$a\/swapfile none swap sw 0 0' /etc/fstab`,
  });
  s.step("use /swapfile now", {
    check: shell`swapon --show=NAME --noheadings | grep -qx /swapfile`,
    run: shell`swapon /swapfile`,
  });
});

/** Adds a package repository of a vendor for this release of the distribution. `fingerprint` is that of its one key. Call it inside a module, before the packages it has. */
export function aptRepository(s: System, name: string, o: { url: string; components: readonly string[]; key: { url: string; fingerprint: string } }) {
  const key = `/etc/apt/keyrings/${name}.gpg`;
  const list = `/etc/apt/sources.list.d/${name}`;
  const isPinned = `gpg --show-keys --with-colons "$key" 2>/dev/null | awk -F: '$1 == "pub" { keys++ } $1 == "fpr" && !first { first = $10 } END { exit !(keys == 1 && first == "${o.key.fingerprint}") }'`;
  s.apt("ca-certificates", "curl", "gnupg");
  s.step(`trust the key of ${name}`, {
    check: shell`key=${key}
${isPinned}`,
    run: shell`folder=$(mktemp -d)
trap 'rm -rf "$folder"' EXIT
curl -fsSL --proto '=https' -o "$folder/key" '${o.key.url}'
if grep -q 'BEGIN PGP' "$folder/key"; then gpg --dearmor <"$folder/key" >"$folder/key.gpg"; else mv "$folder/key" "$folder/key.gpg"; fi
key=$folder/key.gpg
if ! { ${isPinned}; }; then echo "the key at ${o.key.url} is not ${o.key.fingerprint}" >&2; exit 1; fi
install -D -m 644 "$key" ${key}`,
  });
  const want = `. /etc/os-release
want="Types: deb
URIs: ${o.url}
Suites: $VERSION_CODENAME
Components: ${o.components.join(" ")}
Architectures: $(dpkg --print-architecture)
Signed-By: ${key}"`;
  // An installer of the vendor leaves the .list, and apt refuses one repository with two keys.
  s.step(`add the repository ${name}`, {
    check: shell`${want}
[ ! -e ${list}.list ] && [ "$(cat ${list}.sources)" = "$want" ]`,
    run: shell`${want}
printf '%s\n' "$want" >${list}.sources
rm -f ${list}.list`,
    undo: shell`rm -f ${list}.sources`,
  });
}

/** Docker from its own repository. With `rootless` it runs as the user, so no container is root on the machine. Without it the user may use Docker, which amounts to root. */
export const docker = (o: {
  rootless: boolean;
  /** The exact version of each package, as { "docker-ce": "5:29.1.0-1~ubuntu.26.04~resolute" }. Without them the newest is installed once and stays. */
  versions?: { readonly [name: string]: string };
  /** More keys of daemon.json. */
  settings?: { readonly [name: string]: unknown };
}): SystemModule => hold("docker", (s) => {
  aptRepository(s, "docker", {
    url: `https://download.docker.com/linux/${s.distro}`,
    components: ["stable"],
    key: { url: `https://download.docker.com/linux/${s.distro}/gpg`, fingerprint: "9DC858229FC7DD38854AE2D88D81803C0EBFCD88" },
  });
  s.apt("docker-ce", "docker-ce-cli", "docker-ce-rootless-extras", "containerd.io", "docker-buildx-plugin", "docker-compose-plugin", o.versions ?? {});
  const config = (more: object) => `${JSON.stringify({
    // Docker's own firewall rules come before those of ufw, so a published port would be open to everyone.
    ip: "127.0.0.1",
    "default-network-opts": { bridge: { "com.docker.network.bridge.host_binding_ipv4": "127.0.0.1" } },
    "log-driver": "local",
    builder: { gc: { enabled: true, defaultKeepStorage: "10GB" } },
    ...more,
    ...o.settings,
  }, null, 2)}\n`;
  const check = "dockerd --validate --config-file %s";
  if (!o.rootless) {
    addToGroup(s, "docker");
    s.file("/etc/docker/daemon.json", { text: config({ "live-restore": true }), check, then: "systemctl restart docker.service" });
    s.service("docker.service");
    return;
  }
  s.apt("dbus-user-session", "slirp4netns", "uidmap");
  s.step("stop the Docker of root", {
    check: shell`! systemctl is-enabled -q docker.socket docker.service 2>/dev/null && ! systemctl is-active -q docker.socket docker.service`,
    run: shell`systemctl disable --now docker.socket docker.service`,
  });
  s.step("take the user out of docker", {
    check: shell`! id -nG ${s.user} | tr ' ' '\n' | grep -qx docker`,
    run: shell`gpasswd --delete ${s.user} docker`,
  });
  s.file("~/.config/docker/daemon.json", {
    text: config({}),
    check,
    then: "if systemctl --user is-active -q docker.service; then systemctl --user restart docker.service; fi",
  });
  s.step("install the Docker of the user", {
    check: shell`systemctl --user cat docker.service`,
    run: shell`dockerd-rootless-setuptool.sh install`,
    undo: shell`if systemctl --user cat docker.service >/dev/null 2>&1; then dockerd-rootless-setuptool.sh uninstall; fi`,
    user: true,
  });
  s.service("docker.service", { user: true });
  s.step("run the installed version of Docker", {
    check: shell`[ "$(DOCKER_HOST="unix://$XDG_RUNTIME_DIR/docker.sock" docker version --format '{{.Server.Version}}')" = "$(dockerd --version | sed 's/^Docker version \([^,]*\),.*/\1/')" ]`,
    run: shell`systemctl --user restart docker.service`,
    user: true,
  });
});

/** The NVIDIA driver of one branch, such as 580-server, without a desktop. It is in use after the next boot. */
export const nvidia = (branch: string): SystemModule<"ubuntu"> => hold("nvidia", { on: "ubuntu" }, (s) => {
  // Prebuilt modules follow the generic kernel, so a kernel update needs no compiler.
  s.apt(`linux-modules-nvidia-${branch}-generic`, `nvidia-headless-no-dkms-${branch}`, `libnvidia-gl-${branch}`, `nvidia-utils-${branch}`, "vulkan-tools");
  for (const group of ["render", "video"]) addToGroup(s, group);
  // Otherwise every program that opens the GPU starts the card from scratch.
  s.dropIn("nvidia-persistenced.service", "50-persistence", {
    text: "[Service]\nExecStart=\nExecStart=/usr/bin/nvidia-persistenced --user nvidia-persistenced --verbose\n",
  });
});

/** What a headless Chromium needs to run with its sandbox. The browser itself comes from elsewhere. For the sandbox, every program may create user namespaces. */
export const browsers: SystemModule = auto("browsers", (s) => {
  s.apt(
    "fontconfig", "fonts-liberation", "libasound2t64", "libatk-bridge2.0-0t64", "libatk1.0-0t64", "libatspi2.0-0t64",
    "libcairo2", "libcups2t64", "libdrm2", "libgbm1", "libglib2.0-0t64", "libnspr4", "libnss3", "libpango-1.0-0", "libx11-6",
    "libxcb1", "libxcomposite1", "libxdamage1", "libxext6", "libxfixes3", "libxkbcommon0", "libxrandr2",
  );
  // Debian lets every program do that already.
  if (s.distro === "ubuntu") s.sysctl("userns", { "kernel.apparmor_restrict_unprivileged_userns": 0 });
});

/** One sccache server that every checkout shares. Have cargo use it with build.rustc-wrapper = "/usr/bin/sccache". Compilers run inside it, so `memory` limits them all together. */
export const rustCache = (o: { size: `${number}G`; memory: Size; /** The user slice it runs in. */ slice?: `${string}.slice` }): SystemModule => auto("rust-cache", (s) => {
  s.apt("sccache");
  s.service("sccache.service", {
    user: true,
    text: `[Unit]
Description=Compile cache shared by all checkouts

[Service]
Environment=SCCACHE_START_SERVER=1 SCCACHE_NO_DAEMON=1 SCCACHE_IDLE_TIMEOUT=0
Environment=SCCACHE_CACHE_SIZE=${o.size}
ExecStart=/usr/bin/sccache
Restart=on-failure
${o.slice === undefined ? "" : `Slice=${o.slice}\n`}MemoryMax=${mib(o.memory)}M
OOMPolicy=continue
CPUWeight=50
IOWeight=50

[Install]
WantedBy=default.target
`,
  });
});
