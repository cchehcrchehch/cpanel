package agent

import (
	"crypto/sha256"
	"net"
	"regexp"
	"strconv"
	"strings"
	"time"

	"qdpanel/internal/auth"
	"qdpanel/internal/execx"
)

const (
	dbProfilesKey = "agent.database_profiles"
	dbKeyKey      = "agent.database_key"
	dbOutputLimit = 65536
)

var (
	dbNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	dbHostPattern = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

type dbProfile struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"` // mysql | postgres | redis
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username,omitempty"`
	PasswordEnc string `json:"passwordEnc,omitempty"`
	Database    string `json:"database,omitempty"`
	Note        string `json:"note,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

type dbView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Type        string `json:"type"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Username    string `json:"username,omitempty"`
	PasswordSet bool   `json:"passwordSet"`
	Database    string `json:"database,omitempty"`
	Note        string `json:"note,omitempty"`
	CreatedAt   int64  `json:"createdAt"`
	UpdatedAt   int64  `json:"updatedAt"`
}

func (p dbProfile) view() dbView {
	return dbView{ID: p.ID, Name: p.Name, Type: p.Type, Host: p.Host, Port: p.Port, Username: p.Username,
		PasswordSet: p.PasswordEnc != "", Database: p.Database, Note: p.Note, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
}

func (a *Agent) dbKey() ([]byte, error) {
	var hexKey string
	if err := a.store.Get(dbKeyKey, &hexKey); err != nil || hexKey == "" {
		hexKey = auth.RandomToken(32)
		if err := a.store.Set(dbKeyKey, hexKey); err != nil {
			return nil, err
		}
	}
	sum := sha256.Sum256([]byte(hexKey))
	return sum[:], nil
}

func (a *Agent) databases() []dbProfile {
	list := []dbProfile{}
	_ = a.store.Get(dbProfilesKey, &list)
	return list
}

func defaultDBPort(typ string) int {
	switch typ {
	case "mysql":
		return 3306
	case "postgres":
		return 5432
	case "redis":
		return 6379
	}
	return 0
}

func validateDBProfile(name, typ, host, username, database, note string, port int) (string, string, string, string, string, string, int, error) {
	name = strings.TrimSpace(name)
	typ = strings.ToLower(strings.TrimSpace(typ))
	host = strings.TrimSpace(host)
	username = strings.TrimSpace(username)
	database = strings.TrimSpace(database)
	note = strings.TrimSpace(note)
	if name == "" || len(name) > 64 || strings.ContainsAny(name, "\r\n\x00") {
		return "", "", "", "", "", "", 0, badRequest("档案名称必填，最多 64 个字符且不能包含换行")
	}
	switch typ {
	case "mysql", "postgres", "redis":
	default:
		return "", "", "", "", "", "", 0, badRequest("数据库类型只能是 mysql、postgres 或 redis")
	}
	if host == "" || len(host) > 253 || !dbHostPattern.MatchString(host) {
		return "", "", "", "", "", "", 0, badRequest("主机地址无效")
	}
	if port == 0 {
		port = defaultDBPort(typ)
	}
	if port < 1 || port > 65535 {
		return "", "", "", "", "", "", 0, badRequest("端口必须在 1-65535 之间")
	}
	if len(username) > 64 || strings.ContainsAny(username, "\r\n\x00") {
		return "", "", "", "", "", "", 0, badRequest("用户名无效")
	}
	if len(database) > 64 || (database != "" && !dbNamePattern.MatchString(database)) {
		return "", "", "", "", "", "", 0, badRequest("数据库名无效")
	}
	if len(note) > 200 || strings.ContainsAny(note, "\r\n\x00") {
		return "", "", "", "", "", "", 0, badRequest("备注最多 200 个字符")
	}
	return name, typ, host, username, database, note, port, nil
}

func (a *Agent) saveDatabase(req dbProfile) (dbView, error) {
	name, typ, host, username, database, note, port, err := validateDBProfile(req.Name, req.Type, req.Host, req.Username, req.Database, req.Note, req.Port)
	if err != nil {
		return dbView{}, err
	}
	if len(req.PasswordEnc) > 4096 || strings.ContainsRune(req.PasswordEnc, 0) {
		return dbView{}, badRequest("密码无效")
	}
	list := a.databases()
	now := time.Now().Unix()
	if strings.TrimSpace(req.ID) == "" {
		item := dbProfile{ID: "db-" + auth.RandomToken(6), Name: name, Type: typ, Host: host, Port: port, Username: username, Database: database, Note: note, CreatedAt: now, UpdatedAt: now}
		if req.PasswordEnc != "" {
			key, err := a.dbKey()
			if err != nil {
				return dbView{}, err
			}
			enc, err := auth.EncryptSecret(key, req.PasswordEnc)
			if err != nil {
				return dbView{}, err
			}
			item.PasswordEnc = enc
		}
		list = append(list, item)
		if err := a.store.Set(dbProfilesKey, list); err != nil {
			return dbView{}, err
		}
		return item.view(), nil
	}
	for i := range list {
		if list[i].ID != req.ID {
			continue
		}
		list[i].Name, list[i].Type, list[i].Host, list[i].Port = name, typ, host, port
		list[i].Username, list[i].Database, list[i].Note = username, database, note
		list[i].UpdatedAt = now
		if req.PasswordEnc != "" {
			key, err := a.dbKey()
			if err != nil {
				return dbView{}, err
			}
			enc, err := auth.EncryptSecret(key, req.PasswordEnc)
			if err != nil {
				return dbView{}, err
			}
			list[i].PasswordEnc = enc
		}
		if err := a.store.Set(dbProfilesKey, list); err != nil {
			return dbView{}, err
		}
		return list[i].view(), nil
	}
	return dbView{}, notFound("database profile %q not found", req.ID)
}

func (a *Agent) deleteDatabase(id string) error {
	list := a.databases()
	out := make([]dbProfile, 0, len(list))
	found := false
	for _, p := range list {
		if p.ID == id {
			found = true
			continue
		}
		out = append(out, p)
	}
	if !found {
		return notFound("database profile not found")
	}
	return a.store.Set(dbProfilesKey, out)
}

func (a *Agent) findDatabase(id string) (dbProfile, error) {
	for _, p := range a.databases() {
		if p.ID == id {
			return p, nil
		}
	}
	return dbProfile{}, notFound("database profile not found")
}

func (a *Agent) dbPassword(p dbProfile) (string, error) {
	if p.PasswordEnc == "" {
		return "", nil
	}
	key, err := a.dbKey()
	if err != nil {
		return "", err
	}
	return auth.DecryptSecret(key, p.PasswordEnc)
}

func (a *Agent) testDatabase(id string) (map[string]any, error) {
	p, err := a.findDatabase(id)
	if err != nil {
		return nil, err
	}
	addr := net.JoinHostPort(p.Host, strconv.Itoa(p.Port))
	start := time.Now()
	conn, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return nil, badRequest("连接失败 %s: %v", addr, err)
	}
	_ = conn.Close()
	return map[string]any{"ok": true, "target": addr, "latencyMs": time.Since(start).Milliseconds()}, nil
}

func (a *Agent) queryDatabase(id, command string) (map[string]any, error) {
	p, err := a.findDatabase(id)
	if err != nil {
		return nil, err
	}
	command = strings.TrimSpace(command)
	if command == "" || len(command) > 8192 || strings.ContainsRune(command, 0) {
		return nil, badRequest("SQL/命令不能为空且最多 8192 字节")
	}
	password, err := a.dbPassword(p)
	if err != nil {
		return nil, badRequest("无法解密数据库密码")
	}
	hostPort := []string{"-h", p.Host, "-p", strconv.Itoa(p.Port)}
	var bin string
	var args []string
	var env []string
	switch p.Type {
	case "mysql":
		bin = "mysql"
		if !execx.Available(bin) {
			return nil, badRequest("mysql client is not installed on this host")
		}
		args = append(args, "-h", p.Host, "-P", strconv.Itoa(p.Port))
		if p.Username != "" {
			args = append(args, "-u", p.Username)
		}
		if p.Database != "" {
			args = append(args, "-D", p.Database)
		}
		args = append(args, "--batch", "--raw", "-e", command)
		if password != "" {
			env = append(env, "MYSQL_PWD="+password)
		}
	case "postgres":
		bin = "psql"
		if !execx.Available(bin) {
			return nil, badRequest("psql client is not installed on this host")
		}
		args = append(args, "-h", p.Host, "-p", strconv.Itoa(p.Port))
		if p.Username != "" {
			args = append(args, "-U", p.Username)
		}
		if p.Database != "" {
			args = append(args, "-d", p.Database)
		}
		args = append(args, "-X", "-v", "ON_ERROR_STOP=1", "-c", command)
		if password != "" {
			env = append(env, "PGPASSWORD="+password)
		}
	case "redis":
		bin = "redis-cli"
		if !execx.Available(bin) {
			return nil, badRequest("redis-cli is not installed on this host")
		}
		args = append(args, "--raw")
		args = append(args, hostPort...)
		if password != "" {
			env = append(env, "REDISCLI_AUTH="+password)
		}
		fields := strings.Fields(command)
		if len(fields) == 0 {
			return nil, badRequest("Redis 命令不能为空")
		}
		for _, f := range fields {
			if len(f) > 512 || strings.ContainsAny(f, "\r\n\x00") {
				return nil, badRequest("Redis 命令参数无效")
			}
		}
		args = append(args, fields...)
	default:
		return nil, badRequest("unsupported database type")
	}
	out, err := execx.RunEnv(30*time.Second, "", env, bin, args...)
	if len(out) > dbOutputLimit {
		out = out[:dbOutputLimit] + "\n…（输出已截断）"
	}
	if err != nil {
		return nil, badRequest("%s", err.Error())
	}
	return map[string]any{"output": out, "type": p.Type}, nil
}
