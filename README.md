# xcodextract

Extract a versioned SDK sysroot (e.g. `MacOSX27.3.sdk`) from an Xcode installer — on macOS, Linux or Windows.

It does the job of osxcross's `gen_sdk_package_pbzx.sh` + `gen_sdk_package.sh` in a single static binary: no macOS, `xar`, `pbzx`, `cpio` or cgo required.

## Features

- Reads both Xcode download formats, detected by content:
  - `.xip` — xar → pbzx (xz) → cpio
  - `.aea` — Apple Encrypted Archive (profile 0, signed/unencrypted) → Apple Archive
- Parallel decompression; `.aea` segment SHA-256 checksums are verified.
- Writes one directory per selected platform, named with the exact SDK version (`MacOSX27.3.sdk`, `iPhoneOS27.3.sdk`, …).
- Like osxcross, copies the toolchain's libc++ headers into the SDK if it lacks them, and merges the toolchain man pages into `usr/share/man`.
- Preserves permissions, modification times, symlinks and hard links. On Windows, symlinks that cannot be created are replaced by copies of their targets.

## Download

- **xcodextract**: prebuilt binaries for macOS, Linux and Windows (amd64/arm64) on the [Releases](https://github.com/MioYiSama/xcodextract/releases) page.
- **Xcode**: download a `.xip` or `.aea` from [Apple Developer — More Downloads](https://developer.apple.com/download/all/?q=Xcode) (Apple ID sign-in required).

Or build from source (Go 1.27.4+):

```sh
go install github.com/MioYiSama/xcodextract@latest
```

## Usage

```
xcodextract [-o DIR] [-platform MacOSX[,iPhoneOS,...]] [-j N] [-force] <Xcode.xip|Xcode.aea>
```

| Flag | Default | Description |
|---|---|---|
| `-o` | `.` | Output directory |
| `-platform` | `MacOSX` | Comma-separated platforms, case-insensitive: `MacOSX`, `iPhoneOS`, `iPhoneSimulator`, `AppleTVOS`, `AppleTVSimulator`, `WatchOS`, `WatchSimulator`, `XROS`, `XRSimulator`, `DriverKit` |
| `-j` | number of CPUs | Parallel decompression workers |
| `-force` | off | Replace existing SDK directories |

The paths of the extracted SDKs are printed to stdout; progress and warnings go to stderr.

```sh
$ xcodextract -o sdks -platform MacOSX,iPhoneOS Xcode_27.3_beta_2.xip
sdks/MacOSX27.3.sdk
sdks/iPhoneOS27.3.sdk
```

The whole installer is scanned once, since SDK files are spread throughout the archive. Expect roughly half a minute on a recent multi-core machine.

### With osxcross

```sh
xcodextract -o . Xcode.xip
tar -cJf osxcross/tarballs/MacOSX27.3.sdk.tar.xz MacOSX27.3.sdk
```

## Limitations

- Only `.aea` profile 0 (signed, not encrypted) with LZMA or no compression is supported — the variant Apple uses for Xcode.
- Apple's signatures and HMACs are not verified; integrity relies on the `.aea` segment checksums and the exact decoded sizes.

## License

[GPL-2.0](LICENSE)
