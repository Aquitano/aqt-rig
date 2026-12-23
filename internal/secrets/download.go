package secrets

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Aquitano/aqt-rig/internal/state"
)

// Tool is a program aqt-rig can download a pinned version of.
type Tool string

const (
	Varlock    Tool = "varlock"
	TypeScript Tool = "typescript"
	Node       Tool = "node"
)

// InstallHint is how to get a pinned tool this machine lacks: aqt-rig tools downloads it when the
// repo needs it and the tool has a release for this machine. Otherwise there is no hint to give.
func (t Tools) InstallHint(tool Tool) string {
	return installHint(tool, t.needs(tool), Downloads(HostOS(), runtime.GOARCH))
}

func installHint(tool Tool, needed bool, downloads map[Tool]Asset) string {
	if _, ok := downloads[tool]; !needed || !ok {
		return ""
	}
	return downloadHint
}

// downloadHint names the command with no flags: one copied from a run with --repo or --home would
// download for another checkout or into the real home's state folder.
const downloadHint = "aqt-rig tools downloads one for this checkout"

// MissingHint is how to get a pinned tool that is not on the tool path at all: the download of
// aqt-rig tools where there is one, and otherwise another way to put it there.
func (t Tools) MissingHint(tool Tool) string {
	return missingHint(tool, t.needs(tool), Downloads(HostOS(), runtime.GOARCH))
}

func missingHint(tool Tool, needed bool, downloads map[Tool]Asset) string {
	if hint := installHint(tool, needed, downloads); hint != "" || !needed {
		return hint
	}
	return "aqt-rig has no download of " + string(tool) + " for this machine, so install one on the tool path, for example with mise"
}

// needs follows the rule aqt-rig tools uses to decide which tools to offer.
func (t Tools) needs(tool Tool) bool {
	switch tool {
	case Varlock:
		return t.HasSchema()
	case TypeScript:
		return t.HasTSConfig()
	case Node:
		return false
	}
	return false
}

// Packing is how a release asset holds its binary.
type Packing int

const (
	TarGz Packing = iota
	Zip
)

// Asset is one release download: its URL, its SHA-256 and size, how it is packed, and where the
// unpacked download holds the program.
type Asset struct {
	URL     string
	SHA256  string
	Size    int64
	Packing Packing
	// Program is the program's path in the unpacked folder, with slashes. Empty is the tool's own
	// name at the top, with .exe on Windows.
	Program string
}

func (a Asset) program(tool Tool) string {
	switch {
	case a.Program != "":
		return a.Program
	case runtime.GOOS == "windows":
		return string(tool) + ".exe"
	default:
		return string(tool)
	}
}

type pinnedTool struct {
	version string
	assets  map[string]Asset
}

const (
	varlockVersion    = "1.25.0"
	typescriptVersion = "7.1.2"
	nodeVersion       = "26.14.0"
	varlockRelease    = "https://github.com/dmno-dev/varlock/releases/download/varlock%40" + varlockVersion + "/"
	typescriptRelease = "https://github.com/microsoft/TypeScript/releases/download/v" + typescriptVersion + "/"
	nodeRelease       = "https://nodejs.org/dist/v" + nodeVersion + "/"
)

// The sums are those of each release's own checksum file: checksums.txt of
// github.com/dmno-dev/varlock/releases/tag/varlock@1.25.0 (its SHA256SUMS.txt lists only the
// native helpers), and SHASUMS256.txt of nodejs.org/dist/v26.14.0, the latest LTS release on
// 2026-12-05. The TypeScript sums and sizes are those of the assets GitHub lists for
// github.com/microsoft/TypeScript/releases/tag/v7.1.2.
var pinned = map[Tool]pinnedTool{
	Varlock: {version: varlockVersion, assets: map[string]Asset{
		"linux/amd64":      {varlockRelease + "varlock-linux-x64.tar.gz", "46c8bc6bce98878afe70ec3bfe16c8b56cd48a41687ea5418c8ec88844c0d073", 42786566, TarGz, ""},
		"linux/arm64":      {varlockRelease + "varlock-linux-arm64.tar.gz", "900dfc310a8d94023bc74bfe034903fe5580ac69809740e5baf03b96998d9d71", 42718680, TarGz, ""},
		"linux-musl/amd64": {varlockRelease + "varlock-linux-musl-x64.tar.gz", "abc643e6d53498984a8de3f4834a4526715aed4a71135eb9fa5c431ae14ab7f7", 40238486, TarGz, ""},
		"linux-musl/arm64": {varlockRelease + "varlock-linux-musl-arm64.tar.gz", "85ec2c5e3e75582b9f55351eabc9211521f131932c41d1356801eea2971bfac3", 40084480, TarGz, ""},
		"darwin/amd64":     {varlockRelease + "varlock-macos-x64.tar.gz", "20c0615bf813b9fd546d4b846805d4b27c4175a092ad1d6e728e63c344b01791", 33871366, TarGz, ""},
		"darwin/arm64":     {varlockRelease + "varlock-macos-arm64.tar.gz", "7d75d56356537f12f7d52bc5f0a4318936e6d1699df3bc9c733825ad9de00d19", 30762460, TarGz, ""},
		"windows/amd64":    {varlockRelease + "varlock-win-x64.zip", "a53007f5840a2a2b30993688aed70f87f48e55775f9d9030c28b91cd27414759", 42299246, Zip, ""},
	}},
	TypeScript: {version: typescriptVersion, assets: map[string]Asset{
		"linux/amd64":      typescriptAsset("linux-x64", "aebf2043dea481bfe914e5c5243c3cd988ab3b390a412340de0f96583938e866", 11185715),
		"linux/arm64":      typescriptAsset("linux-arm64", "4a04ab4ee5df406b2de7fa09e8c32bdb6992d759cb7d646e176e19bbd8f2d7ea", 10239631),
		"linux-musl/amd64": typescriptAsset("linux-x64", "aebf2043dea481bfe914e5c5243c3cd988ab3b390a412340de0f96583938e866", 11185715),
		"linux-musl/arm64": typescriptAsset("linux-arm64", "4a04ab4ee5df406b2de7fa09e8c32bdb6992d759cb7d646e176e19bbd8f2d7ea", 10239631),
		"darwin/amd64":     typescriptAsset("darwin-x64", "d1765962e9176fda231636bcf6e7b42ac0db538dcf52f01c93786a6cd27a1c60", 11622209),
		"darwin/arm64":     typescriptAsset("darwin-arm64", "2b7fe05be9042551561fe37c9e5e9056d2dd44682593e236246a99c45698e673", 10658185),
		"windows/amd64":    typescriptAsset("win32-x64", "8b337c0f12bdd65c6377bee8a9457e0f9ad5684d738601af0557de550f4b6b66", 11301666),
		"windows/arm64":    typescriptAsset("win32-arm64", "48b913856b0a9dc61c41e755db47c19b41d32b39eb07200617aee8ee173b4646", 10252489),
	}},
	Node: {version: nodeVersion, assets: map[string]Asset{
		"linux/amd64":      nodeAsset("linux-x64", "a7fa9204c3f21869de0e3e6658ad8fbd119ade99de373d5791c3b72a7f34341c", 63855950),
		"linux/arm64":      nodeAsset("linux-arm64", "206121672327663b8b41d73a3a72bd412f4e5d336aad55cbdb3abe4af06787c7", 63136600),
		"linux-musl/amd64": nodeAsset("linux-x64-musl", "aa2362a7060d38d68e42eec92b6044117a447b1435053d0d7a732584520fc75f", 62538603),
		"darwin/amd64":     nodeAsset("darwin-x64", "beb83702da2b17cef03a9b714ece776ccdc4cc424c21d6403e4f5d12d9a74ce8", 59814130),
		"darwin/arm64":     nodeAsset("darwin-arm64", "1c65aaa7d4f1a86e3448f09c536ea45f6e23e2ef472390eee080e9a8deb9a1fe", 58318372),
		"windows/amd64":    nodeAsset("win-x64", "3a86e25cddbf8d669289f91130c59ba6b0d4a0f4726a5a1d85f26ea50806920c", 41097160),
		"windows/arm64":    nodeAsset("win-arm64", "0ac064b041fe012ca8f95ee97f021f1d9538bb01b891d069a26a1874d1a17c20", 36824372),
	}},
}

// nodeAsset is Node's archive for platform, which holds everything in a folder named after it:
// the program is bin/node there, or node.exe on Windows.
func nodeAsset(platform, sha256 string, size int64) Asset {
	folder := "node-v" + nodeVersion + "-" + platform + "/"
	if strings.HasPrefix(platform, "win-") {
		return Asset{nodeRelease + "node-v" + nodeVersion + "-" + platform + ".zip", sha256, size, Zip, folder + "node.exe"}
	}
	return Asset{nodeRelease + "node-v" + nodeVersion + "-" + platform + ".tar.gz", sha256, size, TarGz, folder + "bin/node"}
}

// typescriptAsset is the npm package of TypeScript's compiler for platform, as its GitHub release
// holds it: tsc sits in package/lib beside the lib.*.d.ts files it reads from there. The Linux
// program is static, so the musl systems take it too.
func typescriptAsset(platform, sha256 string, size int64) Asset {
	program := "package/lib/tsc"
	if strings.HasPrefix(platform, "win32-") {
		program += ".exe"
	}
	return Asset{typescriptRelease + "typescript-" + platform + ".tgz", sha256, size, TarGz, program}
}

// Downloads are the pinned tools' assets for one OS and architecture. A tool without one there
// is left out.
func Downloads(goos, goarch string) map[Tool]Asset {
	found := make(map[Tool]Asset, len(pinned))
	for tool, pin := range pinned {
		if asset, ok := pin.assets[goos+"/"+goarch]; ok {
			found[tool] = asset
		}
	}
	return found
}

// HostOS is runtime.GOOS, or linux-musl where the system's own programs run on musl, as on
// Alpine, so the musl builds are the ones downloaded there. It asks /bin/sh, then /bin/ls for a
// static shell, which loader they need, since loader files alone mislead: a glibc system can have
// musl installed beside it, and Alpine's gcompat adds glibc-named loaders.
func HostOS() string {
	return hostOS(runtime.GOOS, interpreter("/bin/sh"), interpreter("/bin/ls"))
}

// hostOS decides by the first of the loaders that is not empty.
func hostOS(goos string, loaders ...string) string {
	for _, loader := range loaders {
		if loader == "" {
			continue
		}
		if goos == "linux" && strings.Contains(path.Base(loader), "ld-musl") {
			return "linux-musl"
		}
		break
	}
	return goos
}

// interpreter is the loader the ELF program at path names, or "" when it names none.
func interpreter(path string) string {
	program, err := elf.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = program.Close() }()
	for _, header := range program.Progs {
		if header.Type == elf.PT_INTERP {
			name, err := io.ReadAll(header.Open())
			if err != nil {
				return ""
			}
			return strings.TrimRight(string(name), "\x00")
		}
	}
	return ""
}

// Version is the version of tool that aqt-rig pins.
func (tool Tool) Version() string {
	return pinned[tool].version
}

func (tool Tool) String() string {
	return string(tool) + " " + tool.Version()
}

const downloadTimeout = 10 * time.Minute

// folder holds aqt-rig's own copy of tool, with what else its download unpacked.
func (t Tools) folder(tool Tool) string {
	return filepath.Join(state.Open(t.Home).Dir(), "tools", string(tool), tool.Version())
}

// Own is aqt-rig's own copy of tool, where the download for this OS and architecture puts it.
func (t Tools) Own(tool Tool) string {
	program := pinned[tool].assets[HostOS()+"/"+runtime.GOARCH].program(tool)
	return filepath.Join(t.folder(tool), filepath.FromSlash(program))
}

// HasOwn says aqt-rig's own copy of tool is there and answers --version, so a broken copy is
// downloaded again.
func (t Tools) HasOwn(ctx context.Context, tool Tool) bool {
	info, err := os.Stat(t.Own(tool))
	return err == nil && info.Mode().IsRegular() && t.version(ctx, t.Own(tool)) != ""
}

// Install downloads asset over HTTPS and makes it aqt-rig's own copy of tool, with what else the
// archive holds, such as Varlock's native helper. Nothing reaches that folder, and so nothing
// runs, before the download matches its SHA-256. A copy that does not answer --version is
// removed, so it never counts as there.
func (t Tools) Install(ctx context.Context, client *http.Client, tool Tool, asset Asset) error {
	if err := t.install(ctx, client, tool, asset); err != nil {
		return fmt.Errorf("install %s: %w", tool, err)
	}
	if _, err := t.answerVersion(ctx, t.Own(tool)); err != nil {
		return errors.Join(fmt.Errorf("install %s: it does not start: %w%s", tool, err, needs(tool)), os.RemoveAll(t.folder(tool)))
	}
	return nil
}

// needs is what tool loads from the system, where aqt-rig knows it, for the reason it does not
// start.
func needs(tool Tool) string {
	if tool != Node {
		return ""
	}
	switch HostOS() {
	case "linux-musl":
		return "; Node needs libstdc++ and libatomic, for example apk add libstdc++ libatomic"
	case "linux":
		return "; Node needs libstdc++ and libatomic"
	}
	return ""
}

func (t Tools) install(ctx context.Context, client *http.Client, tool Tool, asset Asset) error {
	dir := t.folder(tool)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	download, err := os.CreateTemp(filepath.Dir(dir), ".download-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(download.Name()) }()
	err = Fetch(ctx, client, asset, download)
	if closeErr := download.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	staging, err := os.MkdirTemp(filepath.Dir(dir), ".install-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if err := unpack(download.Name(), asset.Packing, staging, asset.program(tool)); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(staging, dir)
}

// ErrNoSuchFile is a server that answered and has no file at the URL.
var ErrNoSuchFile = errors.New("404 Not Found")

// Found says whether raw answers 200 OK, asked as a download is. It reads none of the body.
func Found(ctx context.Context, client *http.Client, raw string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	resp, err := get(ctx, client, raw)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func get(ctx context.Context, client *http.Client, raw string) (*http.Response, error) {
	if client == nil {
		return nil, errors.New("this build cannot download")
	}
	if u, err := url.Parse(raw); err != nil || u.Scheme != "https" {
		return nil, fmt.Errorf("refusing to download %s, which is not an HTTPS URL", raw)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	httpsOnly := *client
	httpsOnly.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != "https" {
			return fmt.Errorf("refusing a redirect to %s, which is not HTTPS", req.URL)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	resp, err := httpsOnly.Do(req)
	if err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, fmt.Errorf("download %s: %w", raw, ErrNoSuchFile)
		}
		return nil, fmt.Errorf("download %s: %s", raw, resp.Status)
	}
	return resp, nil
}

// Fetch streams an HTTPS asset into staging. Only publish the file after the digest matches.
// Tools pin exact sizes. A profile that pins only a digest can download up to 512 MiB.
func Fetch(ctx context.Context, client *http.Client, asset Asset, to io.Writer) error {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	resp, err := get(ctx, client, asset.URL)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	sum := sha256.New()
	limit := asset.Size
	if limit == 0 {
		limit = 512 << 20
	}
	size, err := io.Copy(io.MultiWriter(to, sum), io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("download %s: %w", asset.URL, err)
	}
	if asset.Size == 0 && size > limit {
		return fmt.Errorf("download of %s exceeds 512 MiB", asset.URL)
	}
	if asset.Size != 0 && size != asset.Size {
		return fmt.Errorf("the download of %s has %d bytes, not the pinned %d", asset.URL, size, asset.Size)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != asset.SHA256 {
		return fmt.Errorf("the download of %s has SHA-256 %s, not the pinned %s", asset.URL, got, asset.SHA256)
	}
	return nil
}

// unpack puts what download holds into dir, where it must hold the executable program, a path
// with slashes.
func unpack(download string, packing Packing, dir, program string) error {
	staged := filepath.Join(dir, filepath.FromSlash(program))
	var err error
	switch packing {
	case TarGz:
		err = untar(download, dir)
	case Zip:
		err = unzip(download, dir)
	}
	if err != nil {
		return err
	}
	if info, err := os.Stat(staged); err != nil || !info.Mode().IsRegular() {
		return fmt.Errorf("the download holds no %s", program)
	}
	//nolint:gosec // The program has to be executable, and its sum matched.
	return os.Chmod(staged, 0o755)
}

// place writes one entry of an archive into dir with the entry's permissions, which a macOS app
// bundle such as Varlock's helper keeps. Only folders and regular files are taken, and only
// inside dir.
func place(dir, name string, folder bool, mode fs.FileMode, from io.Reader) error {
	clean := path.Clean(name)
	if clean == "." {
		return nil
	}
	if !fs.ValidPath(clean) || strings.ContainsAny(clean, `\:`) {
		return fmt.Errorf("the download holds %q, which is outside its folder", name)
	}
	target := filepath.Join(dir, filepath.FromSlash(clean))
	if folder {
		return os.MkdirAll(target, 0o750)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode.Perm())
	if err != nil {
		return err
	}
	_, err = io.Copy(out, from)
	return errors.Join(err, out.Close())
}

func untar(archive, dir string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	unzipped, err := gzip.NewReader(file)
	if err != nil {
		return err
	}
	entries := tar.NewReader(unzipped)
	for {
		header, err := entries.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch header.Typeflag {
		case tar.TypeDir, tar.TypeReg:
			err = place(dir, header.Name, header.Typeflag == tar.TypeDir, header.FileInfo().Mode(), entries)
		case tar.TypeSymlink, tar.TypeLink:
			// A link, such as Node's bin/npm, is passed over, so no link can point outside dir.
		default:
			err = fmt.Errorf("the download holds %q, which is neither a file nor a folder", header.Name)
		}
		if err != nil {
			return err
		}
	}
}

func unzip(archive, dir string) error {
	files, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer func() { _ = files.Close() }()
	for _, entry := range files.File {
		mode := entry.Mode()
		if mode&fs.ModeSymlink != 0 {
			continue
		}
		if !mode.IsDir() && !mode.IsRegular() {
			return fmt.Errorf("the download holds %q, which is neither a file nor a folder", entry.Name)
		}
		from, err := entry.Open()
		if err != nil {
			return err
		}
		err = place(dir, entry.Name, mode.IsDir(), mode, from)
		if err := errors.Join(err, from.Close()); err != nil {
			return err
		}
	}
	return nil
}
