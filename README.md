# logiccontentmanager

A macOS LaunchDaemon that keeps a shared Logic Pro sound library in
`/Users/Shared/Logic Pro Library.bundle` usable by every user on the Mac.

## What it does

**On startup**

- If the library bundle is missing, extracts `logiclibrary.tar.zst` into its place.
- Makes the whole library world-writable, the equivalent of:
  ```bash
  chmod -R 777 "/Users/Shared/Logic Pro Library.bundle"
  chmod -R +a "everyone allow read,write,execute,delete,add_file,add_subdirectory,file_inherit,directory_inherit" "/Users/Shared/Logic Pro Library.bundle"
  ```
- If a cleanup is pending (see below) and the Mac booted less than 10 minutes ago, runs it immediately. This covers automatic login and FileVault, where a user is already logged in when the daemon starts.

**While running**

- Scans the library every 30 seconds for changes (files added, removed, resized or modified). Permission changes and Finder's `.DS_Store` files are ignored.
- When a change is detected, marks a cleanup as pending. The pending flag is saved to disk, so it survives restarts and shutdowns.
- If the library is deleted, extracts it again from the archive.

**When the console user changes** (logout, login or fast user switch), if a cleanup is pending:

- Deletes `/Users/*/Music/Audio Music Apps/Databases` for every user, so Logic rebuilds its content databases.
- Reapplies the library permissions.

**While a user is logged in**

- Force-deletes `~/Music/Logic Pro Library.bundle`.
- If `~/Library/Application Support/com.apple.musicapps.content/Logic Pro Library.bookmark` is missing:
  - deletes `~/Music/Audio Music Apps`
  - creates the bookmark pointing at the shared library, running as that user (same method as `demo.zsh`).

  An existing bookmark is never overwritten.

## Install

### Installer package

```bash
./build-pkg.sh -version 1.0.0
```

```bash
sudo installer -pkg build/LogicContentManager-1.0.0.pkg -target /
```

The package is unsigned unless you pass `-sign "Developer ID Installer: Name (TEAMID)"`. Unsigned packages install fine with `installer` or an MDM, but Gatekeeper blocks them on double-click.

### Install script

```bash
./build.sh
```

```bash
sudo ./install.sh
```

To use a different library location:

```bash
sudo ./install.sh -library "/path/to/Logic Pro Library.bundle"
```

### Uninstall

```bash
sudo ./uninstall.sh
```

This removes the daemon and `/usr/local/logiccontentmanager`. The shared library is left in place.

## Installed files

| Path | Purpose |
| --- | --- |
| `/usr/local/logiccontentmanager/logiccontentmanager` | Daemon binary (universal: Apple silicon and Intel) |
| `/usr/local/logiccontentmanager/logiclibrary.tar.zst` | Library archive extracted when the library is missing |
| `/usr/local/logiccontentmanager/state.json` | Last library fingerprint and pending-cleanup flag |
| `/Library/LaunchDaemons/com.logiccontentmanager.plist` | LaunchDaemon (runs as root at boot, restarted if it exits) |
| `/var/log/logiccontentmanager.log` | Log |

## Command-line flags

| Flag | Default | Description |
| --- | --- | --- |
| `-library` | `/Users/Shared/Logic Pro Library.bundle` | Shared library location |
| `-archive` | `/usr/local/logiccontentmanager/logiclibrary.tar.zst` | Archive to extract when the library is missing |
| `-state` | `/usr/local/logiccontentmanager/state.json` | State file |
| `-scan-interval` | `30s` | How often to check the library for changes |
| `-user-interval` | `2s` | How often to check who is logged in |
| `-boot-window` | `10m` | A pending cleanup runs at startup if the Mac booted within this long ago |

To change flags for an installed daemon, edit `ProgramArguments` in the plist, then restart it:

```bash
sudo launchctl bootout system/com.logiccontentmanager
```

```bash
sudo launchctl bootstrap system /Library/LaunchDaemons/com.logiccontentmanager.plist
```

## Building

Requires Go 1.26 or newer (`brew install go`) and the Xcode Command Line Tools.

| Script | Output |
| --- | --- |
| `build.sh` | `build/logiccontentmanager` |
| `build-pkg.sh [-version X] [-sign IDENTITY]` | `build/LogicContentManager-<version>.pkg` |

The archive is decompressed in Go and piped to `/usr/bin/tar`, because macOS's `tar` needs an external `zstd` program for `.zst` files.

## Troubleshooting

Follow the log:

```bash
tail -f /var/log/logiccontentmanager.log
```

Check the daemon is running:

```bash
sudo launchctl print system/com.logiccontentmanager | head -20
```

Check whether a cleanup is pending:

```bash
cat /usr/local/logiccontentmanager/state.json
```

## Repository layout

| File | Purpose |
| --- | --- |
| `main.go` | Daemon source |
| `com.logiccontentmanager.plist` | LaunchDaemon definition |
| `build.sh`, `build-pkg.sh` | Build the binary and the installer package |
| `install.sh`, `uninstall.sh` | Script-based install and removal |
| `pkg/scripts/` | Package preinstall/postinstall scripts |
| `logiclibrary.tar.zst` | Library archive |
| `demo.zsh` | Original bookmark script the daemon's bookmark logic is based on |
