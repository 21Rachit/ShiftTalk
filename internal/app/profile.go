package app

import (
	"bufio"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The bot runs its own copy of a Firefox profile, so it starts logged in to
// Instagram without touching the user's everyday Firefox (D17: the user chose
// a full copy and accepted the risk of a second copy of their cookies).

// FirefoxProfile is one profile listed in Firefox's profiles.ini.
type FirefoxProfile struct {
	Name      string
	Dir       string
	Current   bool // the profile Firefox opens by default
	Instagram bool // has an Instagram login cookie
}

// FirefoxRoot is where Firefox keeps profiles on a Mac.
func FirefoxRoot(home string) string {
	return filepath.Join(home, "Library", "Application Support", "Firefox")
}

// FirefoxProfiles lists the profiles in root/profiles.ini, Firefox's current
// one first.
func FirefoxProfiles(root string) ([]FirefoxProfile, error) {
	f, err := os.Open(filepath.Join(root, "profiles.ini"))
	if err != nil {
		return nil, fmt.Errorf("firefox profiles: %w", err)
	}
	defer f.Close()

	var profiles []FirefoxProfile
	current := map[string]bool{}
	var section string
	var name, path string
	relative := true
	flush := func() {
		if strings.HasPrefix(section, "Profile") && path != "" {
			dir := path
			if relative {
				dir = filepath.Join(root, filepath.FromSlash(path))
			}
			profiles = append(profiles, FirefoxProfile{Name: name, Dir: dir})
		}
		name, path, relative = "", "", true
	}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			flush()
			section = line[1 : len(line)-1]
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch {
		case strings.HasPrefix(section, "Profile") && key == "Name":
			name = value
		case strings.HasPrefix(section, "Profile") && key == "Path":
			path = value
		case strings.HasPrefix(section, "Profile") && key == "IsRelative":
			relative = value != "0"
		case strings.HasPrefix(section, "Install") && key == "Default":
			current[filepath.Join(root, filepath.FromSlash(value))] = true
			current[value] = true // an absolute path
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("firefox profiles: %w", err)
	}
	for i := range profiles {
		profiles[i].Current = current[profiles[i].Dir]
		profiles[i].Instagram = hasInstagramLogin(profiles[i].Dir)
	}
	slices.SortStableFunc(profiles, func(a, b FirefoxProfile) int {
		switch {
		case a.Current && !b.Current:
			return -1
		case b.Current && !a.Current:
			return 1
		}
		return 0
	})
	return profiles, nil
}

// hasInstagramLogin reports whether the profile holds an Instagram session
// cookie. It opens the cookie file read-only and immutable, so a running
// Firefox is not disturbed; any problem just means "don't know" (false).
func hasInstagramLogin(dir string) bool {
	path := filepath.Join(dir, "cookies.sqlite")
	if _, err := os.Stat(path); err != nil {
		return false
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&immutable=1")
	if err != nil {
		return false
	}
	defer db.Close()
	var n int
	err = db.QueryRow(`SELECT COUNT(*) FROM moz_cookies WHERE name = 'sessionid' AND host LIKE '%instagram.com'`).Scan(&n)
	return err == nil && n > 0
}

// skipInProfile is left behind when copying: lock files (they belong to the
// running Firefox), the version stamp and site storage (Playwright's Firefox
// is older than the user's; it can't open storage a newer Firefox wrote, and
// Instagram's page crashed on it; the login lives in cookies, which are
// copied), the saved session (the user's open tabs would reopen in the bot's
// window), and caches.
var skipInProfile = map[string]bool{
	"lock": true, ".parentlock": true, "parent.lock": true,
	"compatibility.ini": true,
	"storage":           true, "webappsstore.sqlite": true, "webappsstore.sqlite-wal": true,
	"storage.sqlite":       true,
	"sessionstore.jsonlz4": true, "sessionstore-backups": true,
	"cache2": true, "startupCache": true, "crashes": true, "minidumps": true,
}

// CopyProfile copies the profile at src to dst, which must not exist yet.
// Folders are 0700 and files 0600; links and special files are skipped. The
// original is only read.
func CopyProfile(src, dst string) error {
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s already exists: remove it first to copy again", dst)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".partial"
	if err := os.RemoveAll(tmp); err != nil {
		return err
	}
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel != "." && skipInProfile[rel] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(tmp, rel)
		switch {
		case d.IsDir():
			return os.Mkdir(target, 0o700)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil // links, sockets: skipped
	})
	if err != nil {
		os.RemoveAll(tmp)
		return fmt.Errorf("copy profile: %w", err)
	}
	return os.Rename(tmp, dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
