// Modified by the kamiyadown contributors; derived from iuroc/bilidown v2.1.1 (Apache-2.0 upstream). See source/UPSTREAM-MODIFICATIONS.md.

package util

import (
	"database/sql"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

func CreateLog(db *sql.DB, content string) error {
	_, err := db.Exec(`INSERT INTO "log" ("content") VALUES (?)`, content)
	return err
}

func GetFields(db *sql.DB, names ...string) (map[string]string, error) {

	if len(names) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(names))
	for i := 0; i < len(names); i++ {
		placeholders[i] = "?"
	}
	query := fmt.Sprintf(`SELECT "name", "value" FROM "field" WHERE "name" IN (%s)`, strings.Join(placeholders, ","))

	values := make([]interface{}, len(names))
	for i := 0; i < len(names); i++ {
		values[i] = names[i]
	}
	row, err := db.Query(query, values...)
	if err != nil {
		return nil, err
	}
	defer row.Close()
	var name, value string
	fields := make(map[string]string)
	for row.Next() {
		if err := row.Scan(&name, &value); err != nil {
			return nil, err
		}
		fields[name] = value
	}
	return fields, row.Err()
}

func SaveFields(db *sql.DB, data [][2]string) error {

	if len(data) == 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO "field" ("name", "value") VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, d := range data {
		_, err = stmt.Exec(d[0], d[1])
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// GetCurrentFolder 获取数据库中的下载保存路径，如果不存在则将默认路径保存到数据库
func GetCurrentFolder(db *sql.DB) (string, error) {
	var folder string
	err := db.QueryRow(`SELECT "value" FROM "field" WHERE "name" = 'download_folder'`).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		folder, err = GetDefaultDownloadFolder()
		if err != nil {
			return "", err
		}
		err = os.MkdirAll(folder, os.ModePerm)
		if err != nil {
			return "", err
		}
		err = SaveDownloadFolder(db, folder)
		if err != nil {
			return "", err
		}
		return folder, nil
	}
	if err != nil {
		return "", err
	}
	err = os.MkdirAll(folder, os.ModePerm)
	if err != nil {
		return "", err
	}
	return folder, nil
}

// SaveDownloadFolder 保存下载路径，不存在则自动创建
func SaveDownloadFolder(db *sql.DB, folder string) error {
	if strings.TrimSpace(folder) == "" {
		return errors.New("下载目录不能为空")
	}
	if err := os.MkdirAll(folder, os.ModePerm); err != nil {
		return err
	}
	info, err := os.Stat(folder)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return errors.New("保存位置必须是文件夹")
	}
	_, err = db.Exec(`INSERT OR REPLACE INTO field(name,value) VALUES('download_folder',?)`, folder)
	return err
}

var defaultDBMu sync.Mutex
var defaultDB *sql.DB
var defaultDBPath = "./data.db"

// SetDefaultDBPath overrides the default SQLite path when running with an explicit --data-dir.
func SetDefaultDBPath(path string) {
	defaultDBMu.Lock()
	if strings.TrimSpace(path) != "" {
		defaultDBPath = path
	}
	defaultDBMu.Unlock()
}

func OpenDatabase(path string) (*sql.DB, error) {
	// Driver pragmas apply to every connection, including a replacement after an error.
	const pragmas = "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-8000)"
	dsn := path
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if strings.ContainsAny(path, "?#%") {
			abs, err := filepath.Abs(path)
			if err != nil {
				return nil, err
			}
			slashPath := filepath.ToSlash(abs)
			if !strings.HasPrefix(slashPath, "/") {
				slashPath = "/" + slashPath
			}
			u := url.URL{Scheme: "file", Path: slashPath, RawQuery: pragmas}
			dsn = u.String()
		} else {
			dsn = path + "?" + pragmas
		}
	} else {
		separator := "?"
		if strings.Contains(path, "?") {
			separator = "&"
		}
		dsn = path + separator + pragmas
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err = db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

func MustGetDB(paths ...string) *sql.DB {
	if len(paths) > 1 {
		panic("MustGetDB accepts at most one path")
	}
	if len(paths) == 1 {
		db, err := OpenDatabase(paths[0])
		if err != nil {
			log.Panicf("open database: %v", err)
		}
		return db
	}
	defaultDBMu.Lock()
	defer defaultDBMu.Unlock()
	if defaultDB == nil {
		db, err := OpenDatabase(defaultDBPath)
		if err != nil {
			log.Panicf("open database: %v", err)
		}
		defaultDB = db
	}
	return defaultDB
}
func CloseDatabase() error {
	defaultDBMu.Lock()
	defer defaultDBMu.Unlock()
	if defaultDB == nil {
		return nil
	}
	_, _ = defaultDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	err := defaultDB.Close()
	defaultDB = nil
	return err
}
