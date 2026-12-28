package gateway

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"codexgateway/internal/oauth"
	"codexgateway/internal/tokenrouter/apikey"
	"golang.org/x/sys/windows"
	_ "modernc.org/sqlite"
)

// The encrypted copy allows explicit clipboard copy in the desktop window.
// API authentication only compares hashes and never decrypts a local key.
func protect(src []byte, decrypt bool) ([]byte, error) {
	if len(src) == 0 {
		return nil, errors.New("密钥为空")
	}
	in := windows.DataBlob{Size: uint32(len(src)), Data: &src[0]}
	var out windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	} else {
		err = windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out)
	}
	if err != nil {
		return nil, fmt.Errorf("Windows 用户凭据保护失败: %w", err)
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(out.Data))))
	p := unsafe.Slice(out.Data, out.Size)
	defer clear(p)
	return append([]byte(nil), p...), nil
}

type Store struct{ db *sql.DB }

type Key struct {
	ID         int64
	Name, Mask string
	Enabled    bool
}
type Record struct {
	Time, Route, Model, Key, Detail  string
	KeyID                            int64
	Status                           int
	Tokens, Millis                   int64
	Input, Output, Cached, Reasoning int64
}
type Stats struct {
	Requests, Success, Tokens, Unknown, Millis int64
}

func OpenStore(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`
 PRAGMA busy_timeout=3000;
 PRAGMA secure_delete=ON;
 CREATE TABLE IF NOT EXISTS config (id INTEGER PRIMARY KEY, account BLOB, port INTEGER NOT NULL DEFAULT 8788);
 INSERT OR IGNORE INTO config(id) VALUES(1);
 CREATE TABLE IF NOT EXISTS keys (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, mask TEXT NOT NULL,
     digest BLOB UNIQUE NOT NULL, cipher BLOB NOT NULL, active BOOLEAN NOT NULL DEFAULT 1);
 CREATE TABLE IF NOT EXISTS logs (id INTEGER PRIMARY KEY, stamp TEXT NOT NULL, route TEXT, model TEXT,
     keyname TEXT, detail TEXT, status INTEGER, tokens INTEGER, millis INTEGER);
 CREATE TABLE IF NOT EXISTS daily (day TEXT PRIMARY KEY, requests INTEGER, success INTEGER, tokens INTEGER, unknown INTEGER, millis INTEGER);
 `)
	s := &Store{db}
	if err == nil {
		err = s.migrateUsage()
	}
	if err == nil {
		var n int
		err = db.QueryRow("SELECT COUNT(*) FROM keys").Scan(&n)
		if err == nil && n == 0 {
			_, err = s.AddKey("默认密钥")
		}
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) config() (oauth.Account, int, error) {
	var a oauth.Account
	var b []byte
	var port int
	if err := s.db.QueryRow("SELECT account,port FROM config WHERE id=1").Scan(&b, &port); err != nil {
		return a, 0, err
	}
	if len(b) > 0 {
		plain, err := protect(b, true)
		if err != nil {
			return a, 0, err
		}
		defer clear(plain)
		if json.Unmarshal(plain, &a) != nil || a.Access == "" || a.AccountID == "" {
			return a, 0, errors.New("账号数据损坏")
		}
	}
	return a, port, nil
}
func (s *Store) saveAccount(a oauth.Account) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	defer clear(b)
	sealed, err := protect(b, false)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("UPDATE config SET account=? WHERE id=1", sealed)
	return err
}
func (s *Store) setPort(port int) error {
	_, err := s.db.Exec("UPDATE config SET port=? WHERE id=1", port)
	return err
}

type execer interface {
	Exec(string, ...any) (sql.Result, error)
}

func insertKey(db execer, name string) (int64, error) {
	key, err := apikey.GenerateAPIKeyString("sk-codex-")
	if err != nil {
		return 0, err
	}
	cipher, err := protect([]byte(key), false)
	if err != nil {
		return 0, err
	}
	digest := sha256.Sum256([]byte(key))
	result, err := db.Exec("INSERT INTO keys(name,mask,digest,cipher) VALUES(?,?,?,?)", name, "sk-codex-••••••••••••"+key[len(key)-6:], digest[:], cipher)
	if err != nil {
		return 0, err
	}
	return result.LastInsertId()
}
func (s *Store) AddKey(name string) (int64, error) {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > 28 || strings.ContainsAny(name, "\r\n\t") {
		return 0, errors.New("名称需为 1 至 28 个字符")
	}
	return insertKey(s.db, name)
}

type queryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

func (s *Store) Keys() ([]Key, error) { return queryKeys(s.db) }

func queryKeys(db queryer) ([]Key, error) {
	rows, err := db.Query("SELECT id,name,mask,active FROM keys ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []Key{}
	for rows.Next() {
		var k Key
		if err := rows.Scan(&k.ID, &k.Name, &k.Mask, &k.Enabled); err != nil {
			return nil, err
		}
		list = append(list, k)
	}
	return list, rows.Err()
}
func (s *Store) Secret(id int64) (string, error) {
	var raw []byte
	if err := s.db.QueryRow("SELECT cipher FROM keys WHERE id=? AND active=1", id).Scan(&raw); err != nil {
		return "", errors.New("密钥已停用或不存在")
	}
	v, err := protect(raw, true)
	defer clear(v)
	return string(v), err
}
func (s *Store) ChangeKey(id int64, action string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var name string
	if tx.QueryRow("SELECT name FROM keys WHERE id=?", id).Scan(&name) != nil {
		return errors.New("密钥不存在")
	}
	switch action {
	case "enable", "disable":
		_, err = tx.Exec("UPDATE keys SET active=? WHERE id=?", action == "enable", id)
	case "delete", "rotate":
		if action == "delete" {
			var count int
			if err := tx.QueryRow("SELECT COUNT(*) FROM keys").Scan(&count); err != nil {
				return err
			}
			if count <= 1 {
				return errors.New("最后一把密钥可停用或重置")
			}
		}
		if _, err = tx.Exec("DELETE FROM keys WHERE id=?", id); err == nil && action == "rotate" {
			_, err = insertKey(tx, name)
		}
	default:
		return errors.New("未知密钥操作")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

// Clear credentials and replace every key together so a previous caller
// cannot inherit the next account's allowance.
func (s *Store) unlink() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE config SET account=NULL; DELETE FROM keys;"); err != nil {
		return err
	}
	if _, err = insertKey(tx, "默认密钥"); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) authenticate(token string) (Key, bool) {
	if len(token) != 73 || !strings.HasPrefix(token, "sk-codex-") {
		return Key{}, false
	}
	digest := sha256.Sum256([]byte(token))
	var key Key
	err := s.db.QueryRow("SELECT id,name FROM keys WHERE digest=? AND active=1", digest[:]).Scan(&key.ID, &key.Name)
	return key, err == nil
}

func (s *Store) record(r Record) error {
	return s.recordAt(r, time.Now())
}

func (s *Store) recordAt(r Record, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now = now.Local()
	if r.Input < 0 || r.Cached > r.Input {
		r.Cached = -1
	}
	if r.Output >= 0 && r.Reasoning > r.Output {
		r.Reasoning = -1
	}
	_, err = tx.Exec(`INSERT INTO logs(stamp,route,model,keyname,detail,status,tokens,millis,
        key_id,input_tokens,output_tokens,cached_tokens,reasoning_tokens) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		now.Format(time.DateTime), r.Route, r.Model, r.Key, r.Detail, r.Status, r.Tokens, r.Millis,
		r.KeyID, r.Input, r.Output, r.Cached, r.Reasoning)
	if err != nil {
		return err
	}
	if err := accumulateUsage(tx, r, now); err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO daily(day,requests,success,tokens,unknown,millis) VALUES(?,1,?,?,?,?)
 ON CONFLICT(day) DO UPDATE SET requests=requests+1,success=success+excluded.success,
 tokens=tokens+excluded.tokens,unknown=unknown+excluded.unknown,millis=millis+excluded.millis`,
		now.Format(time.DateOnly), r.Status == 200, max(r.Tokens, 0), r.Tokens < 0, r.Millis)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("DELETE FROM logs WHERE id<=(SELECT MAX(id)-500 FROM logs); DELETE FROM daily WHERE day<date('now','-30 day');"); err != nil {
		return err
	}
	return tx.Commit()
}
func (s *Store) recent() ([]Record, Stats, error) {
	var stats Stats
	err := s.db.QueryRow("SELECT requests,success,tokens,unknown,millis FROM daily WHERE day=?", time.Now().Format(time.DateOnly)).
		Scan(&stats.Requests, &stats.Success, &stats.Tokens, &stats.Unknown, &stats.Millis)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, stats, err
	}
	rows, err := s.db.Query(`SELECT stamp,route,model,keyname,detail,status,tokens,millis,
        key_id,input_tokens,output_tokens,cached_tokens,reasoning_tokens FROM logs ORDER BY id DESC LIMIT 100`)
	if err != nil {
		return nil, stats, err
	}
	defer rows.Close()
	records := []Record{}
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.Time, &r.Route, &r.Model, &r.Key, &r.Detail, &r.Status, &r.Tokens, &r.Millis,
			&r.KeyID, &r.Input, &r.Output, &r.Cached, &r.Reasoning); err != nil {
			return nil, stats, err
		}
		records = append(records, r)
	}
	return records, stats, rows.Err()
}
func (s *Store) ClearLogs() error { _, err := s.db.Exec("DELETE FROM logs"); return err }
