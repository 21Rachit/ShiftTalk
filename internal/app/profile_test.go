package app

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	_ "modernc.org/sqlite"
)

// P1: the Firefox profiles are listed from profiles.ini, marking the one
// Firefox currently opens, and whether each is logged in to Instagram.
func TestFirefoxProfilesAreListed(t *testing.T) {
	root := t.TempDir()
	ini := `[General]
StartWithLastProfile=1

[Profile1]
Name=default
IsRelative=1
Path=Profiles/aaa.default
Default=1

[Profile0]
Name=default-release
IsRelative=1
Path=Profiles/bbb.default-release

[Profile2]
Name=elsewhere
IsRelative=0
Path=` + filepath.Join(root, "abs") + `

[InstallF51DB99B49518553]
Default=Profiles/bbb.default-release
Locked=1
`
	must(t, os.WriteFile(filepath.Join(root, "profiles.ini"), []byte(ini), 0o600))
	for _, d := range []string{"Profiles/aaa.default", "Profiles/bbb.default-release", "abs"} {
		must(t, os.MkdirAll(filepath.Join(root, d), 0o700))
	}
	writeCookies(t, filepath.Join(root, "Profiles/bbb.default-release"), ".instagram.com", "sessionid")
	writeCookies(t, filepath.Join(root, "abs"), ".instagram.com", "csrftoken") // visited, not logged in

	got, err := FirefoxProfiles(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []FirefoxProfile{
		{Name: "default-release", Dir: filepath.Join(root, "Profiles/bbb.default-release"), Current: true, Instagram: true},
		{Name: "default", Dir: filepath.Join(root, "Profiles/aaa.default")},
		{Name: "elsewhere", Dir: filepath.Join(root, "abs")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("profiles =\n%+v\nwant (current first, then by section)\n%+v", got, want)
	}
}

func writeCookies(t *testing.T, dir, host, name string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(dir, "cookies.sqlite"))
	must(t, err)
	defer db.Close()
	_, err = db.Exec(`CREATE TABLE moz_cookies (id INTEGER PRIMARY KEY, name TEXT, value TEXT, host TEXT, expiry INTEGER);
		INSERT INTO moz_cookies (name, value, host, expiry) VALUES (?, 'x', ?, 99999999999)`, name, host)
	must(t, err)
}

// P2: copying a profile makes a private copy for the bot. Lock files, the
// version stamp, site storage (an older Firefox can't open a newer one's:
// Instagram crashed on it), and the saved session (the user's open tabs)
// stay behind;
// the original is never changed; an existing copy is never overwritten.
func TestCopyProfile(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	files := map[string]string{
		"cookies.sqlite":                        "cookies",
		"prefs.js":                              "prefs",
		"storage/default/x/ls/data.sqlite":      "local storage",
		"webappsstore.sqlite":                   "old local storage",
		"extensions/addon.xpi":                  "addon",
		"lock":                                  "",
		".parentlock":                           "",
		"parent.lock":                           "",
		"compatibility.ini":                     "LastVersion=152.0",
		"sessionstore.jsonlz4":                  "tabs",
		"sessionstore-backups/recovery.jsonlz4": "tabs",
		"cache2/entries/abc":                    "cache",
	}
	for name, body := range files {
		p := filepath.Join(src, name)
		must(t, os.MkdirAll(filepath.Dir(p), 0o755))
		must(t, os.WriteFile(p, []byte(body), 0o644))
	}
	must(t, os.Symlink("/etc/passwd", filepath.Join(src, "link")))
	before := snapshot(t, src)

	dst := filepath.Join(t.TempDir(), "autoreply", "firefox-profile")
	if err := CopyProfile(src, dst); err != nil {
		t.Fatal(err)
	}
	got := snapshot(t, dst)
	want := map[string]string{
		"cookies.sqlite":       "cookies",
		"prefs.js":             "prefs",
		"extensions/addon.xpi": "addon",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("copied %v\nwant %v", got, want)
	}
	if !reflect.DeepEqual(snapshot(t, src), before) {
		t.Error("the original profile changed")
	}
	for _, p := range []string{dst, filepath.Join(dst, "extensions")} {
		if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("%s: mode %v, want 0700", p, fi.Mode().Perm())
		}
	}
	if fi, _ := os.Stat(filepath.Join(dst, "cookies.sqlite")); fi.Mode().Perm() != 0o600 {
		t.Errorf("cookies.sqlite mode %v, want 0600", fi.Mode().Perm())
	}

	if err := CopyProfile(src, dst); err == nil {
		t.Error("copying over an existing profile must be refused")
	}
}

// snapshot reads every regular file under dir.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(b)
		return err
	})
	must(t, err)
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
