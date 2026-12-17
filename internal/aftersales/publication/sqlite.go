package publication

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// OpenReadOnly opens a self-contained, frozen SQLite copy for the offline
// draft and replay commands. It must never be used with a live database.
func OpenReadOnly(path string) (*gorm.DB, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	stat, err := os.Stat(abs)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() == 0 {
		return nil, errors.New("expected an existing nonempty SQLite file")
	}
	// SQLite immutable mode never creates lock files, ignores WAL recovery
	// and assumes a frozen file. Do not accept a copy with pending journals.
	for _, suffix := range []string{"-wal", "-journal"} {
		if _, err := os.Stat(abs + suffix); !os.IsNotExist(err) {
			return nil, errors.New("expected a standalone database snapshot")
		}
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro&immutable=1&_query_only=1"}
	return gorm.Open(sqlite.Open(u.String()), &gorm.Config{Logger: logger.Discard})
}
