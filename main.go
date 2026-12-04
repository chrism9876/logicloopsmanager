// logiccontentmanager is a root LaunchDaemon that keeps a shared
// "Logic Pro Library.bundle" in place, world-writable, and bookmarked for
// whichever user is logged in at the console.
//
// When the shared library changes, the per-user Logic content databases are
// stale. They are deleted (and permissions reapplied) at the next console
// user change: the current user logging out, or another user logging in.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/klauspost/compress/zstd"
	"golang.org/x/sys/unix"
)

const (
	bundleName = "Logic Pro Library.bundle"
	aclEntry   = "everyone allow read,write,execute,delete,add_file,add_subdirectory,file_inherit,directory_inherit"
)

// Per-user Logic database folders that index the library; deleted after it
// changes so Logic rebuilds them.
const dbGlob = "/Users/*/Music/Audio Music Apps/Databases"

var (
	libraryPath  = flag.String("library", "/Users/Shared/"+bundleName, "path of the shared Logic Pro library bundle")
	archivePath  = flag.String("archive", "/usr/local/logiccontentmanager/logiclibrary.tar.zst", "archive to extract when the library is missing")
	statePath    = flag.String("state", "/usr/local/logiccontentmanager/state.json", "file that remembers the library fingerprint and pending cleanup across restarts")
	scanInterval = flag.Duration("scan-interval", 30*time.Second, "how often to check the library for changes")
	userInterval = flag.Duration("user-interval", 2*time.Second, "how often to check who is logged in at the console")
	bootWindow   = flag.Duration("boot-window", 10*time.Minute, "a pending cleanup runs at startup if the Mac booted within this long ago")
)

type state struct {
	Fingerprint string `json:"fingerprint"`
	Pending     bool   `json:"pending"` // library changed; cleanup due at next user change
}

func main() {
	flag.Parse()
	log.SetFlags(log.LstdFlags)
	log.SetPrefix("logiccontentmanager: ")

	lib, err := filepath.Abs(*libraryPath)
	if err != nil {
		log.Fatalf("bad -library path: %v", err)
	}
	*libraryPath = filepath.Clean(lib)
	log.Printf("starting; library=%q archive=%q", *libraryPath, *archivePath)

	if os.Geteuid() != 0 {
		log.Printf("warning: not running as root; permission and cleanup steps will likely fail")
	}

	// Startup: make sure the library exists and is open to everyone.
	if err := ensureLibrary(); err != nil {
		log.Printf("ensure library: %v", err)
	}
	applyPermissions()

	st := loadState()
	if fp, err := fingerprint(*libraryPath); err != nil {
		log.Printf("fingerprint: %v", err)
	} else {
		if st.Fingerprint != "" && st.Fingerprint != fp {
			log.Printf("library changed while the daemon was not running; cleanup pending")
			st.Pending = true
		}
		st.Fingerprint = fp
		saveState(st)
	}

	// A reboot counts as a logout/login. Run a pending cleanup now if we
	// started just after boot: with automatic login (or FileVault) the user
	// may already be logged in, so no user change would ever be observed.
	// Outside the window (daemon restarted mid-session) keep waiting, so the
	// databases are not pulled out from under a running Logic.
	if st.Pending {
		if up, err := uptime(); err != nil {
			log.Printf("boot time: %v", err)
		} else if up < *bootWindow {
			log.Printf("cleanup pending and system booted %s ago; running it now", up.Round(time.Second))
			runCleanup()
			st.Pending = false
			saveState(st)
		}
	}

	current := consoleUser()
	log.Printf("console user: %s", describe(current))
	if current != nil {
		prepareUser(current)
	}

	scanResults := make(chan scanResult, 1)
	go scanner(scanResults)

	userTick := time.NewTicker(*userInterval)
	defer userTick.Stop()
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGTERM, syscall.SIGINT)

	for {
		select {
		case <-sigs:
			saveState(st)
			log.Printf("stopping")
			return

		case r := <-scanResults:
			if r.err != nil {
				if errors.Is(r.err, fs.ErrNotExist) {
					log.Printf("library is missing; restoring from archive")
					if err := ensureLibrary(); err != nil {
						log.Printf("ensure library: %v", err)
						continue
					}
					applyPermissions()
					st.Pending = true
					st.Fingerprint = ""
					saveState(st)
				} else {
					log.Printf("scan: %v", r.err)
				}
				continue
			}
			if r.fp != st.Fingerprint {
				if st.Fingerprint != "" && !st.Pending {
					log.Printf("library change detected; cleanup will run at next logout/login")
				}
				st.Pending = st.Pending || st.Fingerprint != ""
				st.Fingerprint = r.fp
				saveState(st)
			}
			// Keep the bookmark present while someone is logged in.
			if current != nil {
				prepareUser(current)
			}

		case <-userTick.C:
			next := consoleUser()
			if sameUser(current, next) {
				continue
			}
			log.Printf("console user changed: %s -> %s", describe(current), describe(next))
			current = next
			if st.Pending {
				runCleanup()
				st.Pending = false
				saveState(st)
			}
			if current != nil {
				prepareUser(current)
			}
		}
	}
}

// ---------------------------------------------------------------------------
// Library
// ---------------------------------------------------------------------------

// ensureLibrary extracts the archive if the library bundle does not exist.
// The archive holds a top-level "Logic Pro Library.bundle"; it is extracted
// next to the target and renamed into place, so -library may use any name.
func ensureLibrary() error {
	if _, err := os.Stat(*libraryPath); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	parent := filepath.Dir(*libraryPath)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".logiccontentmanager-extract-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	log.Printf("extracting %s into %s", *archivePath, parent)
	if err := extract(*archivePath, tmp); err != nil {
		return fmt.Errorf("extract: %w", err)
	}
	extracted := filepath.Join(tmp, bundleName)
	if _, err := os.Stat(extracted); err != nil {
		return fmt.Errorf("archive did not contain %q: %w", bundleName, err)
	}
	if err := os.Rename(extracted, *libraryPath); err != nil {
		return err
	}
	log.Printf("extracted library to %s", *libraryPath)
	return nil
}

// extract unpacks a tar archive into dir. macOS's bsdtar has no built-in
// zstd support (it shells out to a `zstd` binary that is usually absent and
// never on launchd's PATH), so .zst archives are decompressed here and the
// plain tar stream is piped to /usr/bin/tar.
func extract(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()

	c := exec.Command("/usr/bin/tar", "-xf", "-", "--no-same-owner", "-C", dir)
	if strings.HasSuffix(archive, ".zst") || strings.HasSuffix(archive, ".zstd") {
		dec, err := zstd.NewReader(f)
		if err != nil {
			return err
		}
		defer dec.Close()
		c.Stdin = dec
	} else {
		c.Stdin = f // let tar detect gzip/bzip2/xz itself
	}
	return runCmd(c)
}

// applyPermissions is the equivalent of:
//
//	chmod -R 777 <library>
//	chmod -R +a "everyone allow ..." <library>
//
// chmod +a does not add an entry that is already present, so this is safe to
// repeat. Neither command changes modification times, so it does not show up
// as a library change.
func applyPermissions() {
	if err := run("/bin/chmod", "-R", "777", *libraryPath); err != nil {
		log.Printf("chmod 777: %v", err)
	}
	if err := run("/bin/chmod", "-R", "+a", aclEntry, *libraryPath); err != nil {
		log.Printf("chmod +a: %v", err)
	}
}

// runCleanup deletes every user's Audio Music Apps/Databases folder and
// reapplies the library permissions.
func runCleanup() {
	log.Printf("running cleanup for library change")
	matches, err := filepath.Glob(dbGlob)
	if err != nil {
		log.Printf("glob: %v", err)
	}
	for _, p := range matches {
		if err := os.RemoveAll(p); err != nil {
			log.Printf("delete %s: %v", p, err)
		} else {
			log.Printf("deleted %s", p)
		}
	}
	applyPermissions()
}

type scanResult struct {
	fp  string
	err error
}

func scanner(out chan<- scanResult) {
	t := time.NewTicker(*scanInterval)
	defer t.Stop()
	for range t.C {
		fp, err := fingerprint(*libraryPath)
		out <- scanResult{fp, err}
	}
}

// fingerprint hashes the name, type, size and modification time of every
// entry under root. Permission and ACL changes do not alter it; Finder's
// .DS_Store files are ignored.
func fingerprint(root string) (string, error) {
	if _, err := os.Stat(root); err != nil {
		return "", err
	}
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p != root {
				return nil // removed mid-walk; the next scan sees it
			}
			return err
		}
		if d.Name() == ".DS_Store" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		rel, _ := filepath.Rel(root, p)
		fmt.Fprintf(h, "%s\x00%d\x00%d\x00%d\n", rel, info.Mode().Type(), info.Size(), info.ModTime().UnixNano())
		return nil
	})
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// ---------------------------------------------------------------------------
// Users
// ---------------------------------------------------------------------------

// consoleUser returns the user that owns /dev/console, or nil at the login
// window (root) or in Setup Assistant (_mbsetupuser).
func consoleUser() *user.User {
	info, err := os.Stat("/dev/console")
	if err != nil {
		return nil
	}
	sys, ok := info.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid == 0 {
		return nil
	}
	u, err := user.LookupId(strconv.FormatUint(uint64(sys.Uid), 10))
	if err != nil || u.Username == "_mbsetupuser" || u.Username == "loginwindow" {
		return nil
	}
	return u
}

func sameUser(a, b *user.User) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Uid == b.Uid
}

func describe(u *user.User) string {
	if u == nil {
		return "(none)"
	}
	return u.Username
}

// prepareUser removes the user's own copy of the library bundle and makes
// sure their Logic content bookmark points at the shared library.
func prepareUser(u *user.User) {
	local := filepath.Join(u.HomeDir, "Music", bundleName)
	if filepath.Clean(local) != *libraryPath {
		if _, err := os.Lstat(local); err == nil {
			if err := os.RemoveAll(local); err != nil {
				log.Printf("remove %s: %v", local, err)
			} else {
				log.Printf("removed %s", local)
			}
		}
	}
	if err := ensureBookmark(u); err != nil {
		log.Printf("bookmark for %s: %v", u.Username, err)
	}
}

// Same JXA as Demo.zsh: a minimal bookmark (NSURLBookmarkCreationMinimalBookmark)
// to the library, written to the user's Logic content folder.
const bookmarkJXA = `ObjC.import("Foundation")
function run(argv) {
    var targetURL = $.NSURL.fileURLWithPathIsDirectory(argv[0], true)
    var data = targetURL.bookmarkDataWithOptionsIncludingResourceValuesForKeysRelativeToURLError(0x200, $(), $(), $())
    if (!data || !data.writeToFileAtomically(argv[1], true)) {
        throw new Error("Could not write bookmark: " + argv[1])
    }
}`

// ensureBookmark creates the bookmark if it is missing. An existing bookmark
// is left alone, since Logic may have refreshed it. The work runs as the user
// so the files are theirs.
func ensureBookmark(u *user.User) error {
	dir := filepath.Join(u.HomeDir, "Library", "Application Support", "com.apple.musicapps.content")
	path := filepath.Join(dir, "Logic Pro Library.bookmark")
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	if _, err := os.Stat(*libraryPath); err != nil {
		return fmt.Errorf("library not found: %w", err)
	}

	// No bookmark means Logic's per-user content state cannot be trusted:
	// start the user over with a clean Audio Music Apps folder.
	ama := filepath.Join(u.HomeDir, "Music", "Audio Music Apps")
	if rel, err := filepath.Rel(ama, *libraryPath); err == nil && (rel == "." || !strings.HasPrefix(rel, "..")) {
		log.Printf("not deleting %s: it contains the library", ama)
	} else if _, err := os.Lstat(ama); err == nil {
		if err := os.RemoveAll(ama); err != nil {
			log.Printf("remove %s: %v", ama, err)
		} else {
			log.Printf("removed %s (bookmark was missing)", ama)
		}
	}

	uid, err1 := strconv.ParseUint(u.Uid, 10, 32)
	gid, err2 := strconv.ParseUint(u.Gid, 10, 32)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	asUser := func(name string, args ...string) *exec.Cmd {
		c := exec.Command(name, args...)
		c.Dir = "/"
		c.Env = []string{"HOME=" + u.HomeDir, "USER=" + u.Username, "LOGNAME=" + u.Username, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		if os.Geteuid() == 0 {
			c.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}}
		}
		return c
	}
	if err := runCmd(asUser("/bin/mkdir", "-p", dir)); err != nil {
		return err
	}
	jxa := asUser("/usr/bin/osascript", "-l", "JavaScript", "-", *libraryPath, path)
	jxa.Stdin = strings.NewReader(bookmarkJXA)
	if err := runCmd(jxa); err != nil {
		return err
	}
	if err := runCmd(asUser("/bin/chmod", "600", path)); err != nil {
		return err
	}
	log.Printf("created bookmark %s", path)
	return nil
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

func run(name string, args ...string) error {
	return runCmd(exec.Command(name, args...))
}

func runCmd(c *exec.Cmd) error {
	out, err := c.CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if len(msg) > 2000 {
			msg = msg[:2000] + "..."
		}
		return fmt.Errorf("%s: %w: %s", filepath.Base(c.Path), err, msg)
	}
	return nil
}

// uptime returns how long ago the system booted (kern.boottime).
func uptime() (time.Duration, error) {
	tv, err := unix.SysctlTimeval("kern.boottime")
	if err != nil {
		return 0, err
	}
	return time.Since(time.Unix(tv.Sec, int64(tv.Usec)*1000)), nil
}

func loadState() state {
	var st state
	b, err := os.ReadFile(*statePath)
	if err != nil {
		return st
	}
	if err := json.Unmarshal(b, &st); err != nil {
		log.Printf("ignoring unreadable state file: %v", err)
		return state{}
	}
	return st
}

func saveState(st state) {
	b, _ := json.MarshalIndent(st, "", "  ")
	if err := os.MkdirAll(filepath.Dir(*statePath), 0o755); err != nil {
		log.Printf("save state: %v", err)
		return
	}
	tmp := *statePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o644); err != nil {
		log.Printf("save state: %v", err)
		return
	}
	if err := os.Rename(tmp, *statePath); err != nil {
		log.Printf("save state: %v", err)
	}
}
